package atrestfs

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"

	"github.com/lgldsilva/jackui/internal/atrest"
)

// journalPrefix names the per-file header journal a rotation keeps while it
// rewrites a container header. It starts with tempPrefix (hidden from
// listings) but is NOT a writeAtomic temp name, so the boot reclaim never
// deletes it: the next rotation run needs it to repair a torn header write.
const journalPrefix = tempPrefix + "rot-"

// ErrRotateConflict reports a directory where both the old and the new
// protected name of one entry exist: something other than the rotation wrote
// there, and guessing which one is authoritative could lose data.
var ErrRotateConflict = errors.New("atrestfs: rotation found both the old and the new name of an entry")

// Rotation rewrites a namespace from one scope key to another: every protected
// entry name, every directory marker and index, and every container header
// (only the sealed file key, 60 bytes; content is never re-encrypted). It needs
// both keys for its whole life and is idempotent: each step checks which key
// already opens the item, so a crash or a pause at any point resumes cleanly.
//
// A directory's marker is re-sealed LAST (post-order). A marker that opens
// with the new key therefore proves its whole subtree is done, and a resumed
// run skips it without descending.
type Rotation struct {
	root           string
	oldKey, newKey []byte
	oldNames       []byte
	newNames       []byte
	// OnFile is called once per container visited (rotated or already done),
	// for progress. nil is allowed.
	OnFile func(rel string)
}

// NewRotation prepares a rotation of the namespace rooted at root.
func NewRotation(root string, oldKey, newKey []byte) (*Rotation, error) {
	if len(oldKey) != atrest.KeySize || len(newKey) != atrest.KeySize {
		return nil, fmt.Errorf("%w: scope keys must be %d bytes", atrest.ErrKey, atrest.KeySize)
	}
	if bytes.Equal(oldKey, newKey) {
		return nil, fmt.Errorf("%w: rotation needs a different key", atrest.ErrKey)
	}
	oldNames, err := atrest.NameKey(oldKey)
	if err != nil {
		return nil, err
	}
	newNames, err := atrest.NameKey(newKey)
	if err != nil {
		return nil, err
	}
	abs, err := filepath.Abs(root)
	if err != nil {
		return nil, err
	}
	return &Rotation{root: abs, oldKey: oldKey, newKey: newKey, oldNames: oldNames, newNames: newNames}, nil
}

// Run rotates the whole tree. ctx cancellation stops between items (pause);
// the tree is then valid under a mix of both keys and Run resumes it.
func (r *Rotation) Run(ctx context.Context) error {
	if _, err := os.Lstat(filepath.Join(r.root, atrest.MarkerName)); err != nil {
		return fmt.Errorf("atrestfs: not an encrypted mount: %w", err)
	}
	return r.rotateDir(ctx, r.root, "")
}

// CountFiles counts the containers a rotation will visit (regular files named
// in a sealed index), for the job's files_total. Legacy plaintext files are
// not counted: rotation leaves them alone.
func (r *Rotation) CountFiles(ctx context.Context) (int64, error) {
	var n int64
	err := filepath.WalkDir(r.root, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if ctx.Err() != nil {
			return ctx.Err()
		}
		if d.Type().IsRegular() && isEntryName(d.Name()) && !isLegacyName(d.Name()) {
			n++
		}
		return nil
	})
	return n, err
}

// isEntryName filters the namespace's own files out of a disk walk.
func isEntryName(name string) bool {
	return name != atrest.MarkerName && name != atrest.IndexName && !hasTempPrefix(name) &&
		!stagingName.MatchString(name)
}

// isLegacyName approximates "not a digest" for counting: digests are exactly
// 22 base64url characters. A legacy file that happens to look like a digest is
// only miscounted, never rotated (rotation follows the index).
func isLegacyName(name string) bool {
	return len(name) != 22
}

func hasTempPrefix(name string) bool {
	return len(name) >= len(tempPrefix) && name[:len(tempPrefix)] == tempPrefix
}

// rotateDir rotates one directory and, recursively, its subtree.
func (r *Rotation) rotateDir(ctx context.Context, dir, rel string) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	rawMarker, err := os.ReadFile(filepath.Join(dir, atrest.MarkerName))
	if errors.Is(err, fs.ErrNotExist) {
		return nil // legacy plaintext directory: nothing protected inside
	}
	if err != nil {
		return err
	}
	if _, _, err := atrest.OpenMarker(r.newKey, rawMarker); err == nil {
		return nil // marker re-sealed last: the whole subtree is done
	}
	dirID, name, err := atrest.OpenMarker(r.oldKey, rawMarker)
	if err != nil {
		return fmt.Errorf("atrestfs: rotate %q: marker opens with neither key: %w", rel, err)
	}
	idx, err := r.renameEntries(dir, rel, dirID)
	if err != nil {
		return err
	}
	if err := r.rotateChildren(ctx, dir, rel, idx); err != nil {
		return err
	}
	marker, err := atrest.SealMarker(r.newKey, dirID, name)
	if err != nil {
		return err
	}
	return writeAtomic(filepath.Join(dir, atrest.MarkerName), marker)
}

// renameEntries moves every protected child from its old-key digest to its
// new-key digest and writes the new index. The index is rewritten whatever
// key it currently opens with, so a crash between renames and the index
// write is repaired on the next run.
func (r *Rotation) renameEntries(dir, rel string, dirID [16]byte) (map[string]string, error) {
	idx, err := r.openIndex(dir)
	if err != nil {
		return nil, fmt.Errorf("atrestfs: rotate %q: %w", rel, err)
	}
	next := make(map[string]string, len(idx))
	for disk, name := range idx {
		if disk == name { // adopted legacy entry keeps its plaintext name
			next[disk] = name
			continue
		}
		newDisk := atrest.DiskName(r.newNames, dirID, name)
		if err := r.moveEntry(dir, atrest.DiskName(r.oldNames, dirID, name), newDisk); err != nil {
			return nil, fmt.Errorf("atrestfs: rotate %q: %w", filepath.Join(rel, name), err)
		}
		next[newDisk] = name
	}
	raw, err := atrest.SealIndex(r.newKey, next)
	if err != nil {
		return nil, err
	}
	if err := writeAtomic(filepath.Join(dir, atrest.IndexName), raw); err != nil {
		return nil, err
	}
	return next, nil
}

// moveEntry renames oldDisk to newDisk inside dir. Done already (only the new
// name exists) and vanished (neither exists) are both fine.
func (r *Rotation) moveEntry(dir, oldDisk, newDisk string) error {
	from, to := filepath.Join(dir, oldDisk), filepath.Join(dir, newDisk)
	_, oldErr := os.Lstat(from)
	_, newErr := os.Lstat(to)
	switch {
	case oldErr == nil && newErr == nil:
		return ErrRotateConflict
	case oldErr == nil:
		return os.Rename(from, to)
	case errors.Is(oldErr, fs.ErrNotExist):
		return nil
	default:
		return oldErr
	}
}

// openIndex reads a directory index sealed under either key.
func (r *Rotation) openIndex(dir string) (map[string]string, error) {
	raw, err := os.ReadFile(filepath.Join(dir, atrest.IndexName))
	if errors.Is(err, fs.ErrNotExist) {
		return map[string]string{}, nil
	}
	if err != nil {
		return nil, err
	}
	if idx, err := atrest.OpenIndex(r.newKey, raw); err == nil {
		return idx, nil
	}
	return atrest.OpenIndex(r.oldKey, raw)
}

// rotateChildren descends into protected subdirectories and rewraps every
// protected container. Symlinks are never followed.
func (r *Rotation) rotateChildren(ctx context.Context, dir, rel string, idx map[string]string) error {
	for disk, name := range idx {
		if err := ctx.Err(); err != nil {
			return err
		}
		p := filepath.Join(dir, disk)
		st, err := os.Lstat(p)
		if errors.Is(err, fs.ErrNotExist) {
			continue // index entry for a vanished name, as List treats it
		}
		if err != nil {
			return err
		}
		childRel := filepath.Join(rel, name)
		switch {
		case st.IsDir():
			err = r.rotateDir(ctx, p, childRel)
		case st.Mode().IsRegular():
			err = r.rotateFile(p, childRel)
		}
		if err != nil {
			return err
		}
	}
	return nil
}

// rotateFile rewraps one container header (see rewrapHeader) and reports it.
func (r *Rotation) rotateFile(p, rel string) error {
	if err := rewrapHeader(p, r.oldKey, r.newKey); err != nil {
		return fmt.Errorf("atrestfs: rotate %q: %w", rel, err)
	}
	if r.OnFile != nil {
		r.OnFile(rel)
	}
	return nil
}
