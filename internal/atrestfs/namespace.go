// Package atrestfs maps plaintext paths to on-disk names inside an encrypted
// mount. The mount's tree stays ordinary directories, but every name written by
// JackUI is a keyed digest and every directory carries a sealed marker (its
// stable identity) plus a sealed index (digest → plaintext name for listings).
//
// Properties this package provides:
//
//   - The same name under different parents yields a different digest, and the
//     digest reveals nothing without the mount key.
//   - Moving or renaming a directory rewrites only the moved directory's own
//     name: descendants derive from its identity, which travels with it.
//   - Legacy plaintext entries remain resolvable and listed until migrated; new
//     entries are always digests.
//   - A missing marker/index is refused rather than guessed.
//
// Path safety stays in the caller (Browser.ResolvePath): this package maps an
// already-validated relative path, and ValidateName rejects structural names.
package atrestfs

import (
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"

	"github.com/lgldsilva/jackui/internal/atrest"
)

// Entry is one directory entry as the UI sees it.
type Entry struct {
	Name      string
	DiskName  string
	IsDir     bool
	Encrypted bool // false for a legacy plaintext entry
}

// Namespace is one encrypted mount root. It is safe for concurrent use within a
// process; the on-disk index update is serialized by mu.
type Namespace struct {
	root     string
	scopeKey []byte
	nameKey  []byte

	mu sync.Mutex
}

// Open roots a namespace at an existing or new mount directory. The root marker
// is created on first use, named after the directory (the name is sealed, never
// stored on disk).
func Open(root string, scopeKey []byte) (*Namespace, error) {
	if len(scopeKey) != atrest.KeySize {
		return nil, fmt.Errorf("%w: scope key must be %d bytes", atrest.ErrKey, atrest.KeySize)
	}
	abs, err := filepath.Abs(root)
	if err != nil {
		return nil, err
	}
	nameKey, err := atrest.NameKey(scopeKey)
	if err != nil {
		return nil, err
	}
	ns := &Namespace{root: abs, scopeKey: scopeKey, nameKey: nameKey}
	if err := os.MkdirAll(abs, 0o755); err != nil {
		return nil, fmt.Errorf("atrestfs: root: %w", err)
	}
	ns.mu.Lock()
	defer ns.mu.Unlock()
	if _, err := os.Lstat(filepath.Join(abs, atrest.MarkerName)); errors.Is(err, fs.ErrNotExist) {
		if err := ns.createDirLocked(abs, filepath.Base(abs)); err != nil {
			return nil, err
		}
	}
	return ns, nil
}

// Root is the absolute mount root.
func (n *Namespace) Root() string { return n.root }

// Resolve maps an existing plaintext relative path to its on-disk absolute
// path. A component that only exists as a legacy plaintext name resolves to
// that name.
func (n *Namespace) Resolve(rel string) (string, error) {
	n.mu.Lock()
	defer n.mu.Unlock()
	return n.resolveLocked(rel)
}

// EnsureFile maps rel for writing, creating missing directories and index
// entries, and returns the on-disk path. The file itself is not created.
func (n *Namespace) EnsureFile(rel string) (string, error) {
	n.mu.Lock()
	defer n.mu.Unlock()
	return n.ensureLocked(rel, false)
}

// StageFile maps rel like EnsureFile but does NOT publish the index entry yet.
// The caller writes ciphertext to tmp, verifies it and calls commit, which
// renames it to final and only then makes the name resolvable. A crash before
// commit leaves the plaintext source authoritative and the tmp file reclaimed
// by the next run, so a half-written container is never listed.
func (n *Namespace) StageFile(rel string) (tmp, final string, commit func() error, abort func(), err error) {
	n.mu.Lock()
	defer n.mu.Unlock()
	clean, err := cleanRel(rel)
	if err != nil {
		return "", "", nil, nil, err
	}
	if clean == "" {
		return "", "", nil, nil, fmt.Errorf("%w: refusing to stage the mount root", fs.ErrInvalid)
	}
	final, err = n.ensureLocked(clean, false)
	if err != nil {
		return "", "", nil, nil, err
	}
	parent := filepath.Dir(final)
	digest := filepath.Base(final)
	name := filepath.Base(clean)
	suffix, err := randomSuffix()
	if err != nil {
		return "", "", nil, nil, err
	}
	tmp = final + ".migrating-" + suffix
	commit = func() error {
		n.mu.Lock()
		defer n.mu.Unlock()
		// Rename first so playback never sees an index entry without its bytes:
		// between the two steps Resolve still falls back to the legacy plaintext
		// source. A crash in that window leaves an unindexed container beside the
		// plaintext; the next migration run overwrites it and indexes it.
		if err := os.Rename(tmp, final); err != nil {
			return err
		}
		return n.addIndexEntryLocked(parent, digest, name)
	}
	abort = func() { _ = os.Remove(tmp) }
	return tmp, final, commit, abort, nil
}

// EnsureDir maps rel for a directory, creating it (marker + index) when
// missing.
func (n *Namespace) EnsureDir(rel string) (string, error) {
	n.mu.Lock()
	defer n.mu.Unlock()
	return n.ensureLocked(rel, true)
}

// List returns the entries of an existing directory, merging sealed index
// entries with legacy plaintext names.
func (n *Namespace) List(rel string) ([]Entry, error) {
	n.mu.Lock()
	defer n.mu.Unlock()
	dir, err := n.resolveLocked(rel)
	if err != nil {
		return nil, err
	}
	_, idx, err := n.readMetaLocked(dir)
	if err != nil {
		return nil, err
	}
	disk, err := os.ReadDir(dir)
	if err != nil {
		return nil, err
	}
	byDisk := make(map[string]Entry, len(disk))
	for _, d := range disk {
		if d.Name() == atrest.MarkerName || d.Name() == atrest.IndexName || strings.HasPrefix(d.Name(), tempPrefix) {
			continue
		}
		byDisk[d.Name()] = Entry{Name: d.Name(), DiskName: d.Name(), IsDir: d.IsDir()}
	}
	var out []Entry
	for digest, name := range idx {
		e, ok := byDisk[digest]
		if !ok {
			continue // index entry for a vanished disk name
		}
		e.Name, e.Encrypted = name, true
		out = append(out, e)
		delete(byDisk, digest)
	}
	for _, e := range byDisk { // legacy plaintext entries
		out = append(out, e)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Name < out[j].Name })
	return out, nil
}

// Remove deletes rel (file or directory subtree) and its index entry. The
// namespace root cannot be removed.
func (n *Namespace) Remove(rel string) error {
	n.mu.Lock()
	defer n.mu.Unlock()
	clean, err := cleanRel(rel)
	if err != nil {
		return err
	}
	if clean == "" {
		return fmt.Errorf("%w: refusing to remove the mount root", fs.ErrInvalid)
	}
	disk, err := n.resolveLocked(clean)
	if err != nil {
		return err
	}
	parent := filepath.Dir(disk)
	base := filepath.Base(disk)
	_, idx, err := n.readMetaLocked(parent)
	if err != nil {
		return err
	}
	if err := os.RemoveAll(disk); err != nil {
		return err
	}
	if _, encrypted := idx[base]; encrypted {
		delete(idx, base)
		if err := n.writeIndexLocked(parent, idx); err != nil {
			return err
		}
	}
	return nil
}

// Rename moves rel to dst inside the same namespace. Directory children keep
// their names: only the moved entry's own digest changes.
func (n *Namespace) Rename(rel, dst string) error {
	n.mu.Lock()
	defer n.mu.Unlock()
	cleanFrom, err := cleanRel(rel)
	if err != nil {
		return err
	}
	if cleanFrom == "" {
		return fmt.Errorf("%w: refusing to rename the mount root", fs.ErrInvalid)
	}
	from, err := n.resolveLocked(cleanFrom)
	if err != nil {
		return err
	}
	to, err := n.ensureLocked(dst, false)
	if err != nil {
		return err
	}
	if _, err := os.Lstat(to); err == nil {
		return fmt.Errorf("%w: %s", fs.ErrExist, dst)
	}
	if err := os.Rename(from, to); err != nil {
		return err
	}
	fromParent, toParent := filepath.Dir(from), filepath.Dir(to)
	if err := n.dropIndexEntryLocked(fromParent, filepath.Base(from)); err != nil {
		return err
	}
	return n.addIndexEntryLocked(toParent, filepath.Base(to), filepath.Base(dst))
}

// resolveLocked walks rel component by component under the lock.
func (n *Namespace) resolveLocked(rel string) (string, error) {
	clean, err := cleanRel(rel)
	if err != nil {
		return "", err
	}
	if clean == "" {
		// Resolving the root still authenticates its marker: a tampered or
		// missing root metadata must never pass as a valid namespace.
		if _, _, err := n.readMetaLocked(n.root); err != nil {
			return "", err
		}
		return n.root, nil
	}
	cur := n.root
	for _, part := range splitRel(clean) {
		next, err := n.childDiskNameLocked(cur, part, true)
		if err != nil {
			return "", err
		}
		cur = filepath.Join(cur, next)
	}
	if _, err := os.Lstat(cur); err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			return "", fmt.Errorf("%w: %s", fs.ErrNotExist, rel)
		}
		return "", err
	}
	return cur, nil
}

// ensureLocked creates missing components for a write.
func (n *Namespace) ensureLocked(rel string, dir bool) (string, error) {
	clean, err := cleanRel(rel)
	if err != nil {
		return "", err
	}
	parts := splitRel(clean)
	cur := n.root
	for i, part := range parts {
		last := i == len(parts)-1
		disk, err := n.childDiskNameLocked(cur, part, false)
		if err != nil {
			return "", err
		}
		next := filepath.Join(cur, disk)
		if !last || dir {
			if err := n.ensureChildDirLocked(cur, part, next); err != nil {
				return "", err
			}
		} else if err := n.addIndexEntryLocked(cur, disk, part); err != nil {
			return "", err
		}
		cur = next
	}
	return cur, nil
}

// ensureChildDirLocked creates a directory (marker + index) if it is missing.
func (n *Namespace) ensureChildDirLocked(parent, name, disk string) error {
	_, idx, err := n.readMetaLocked(parent)
	if err != nil {
		return err
	}
	if err := os.MkdirAll(disk, 0o755); err != nil {
		return err
	}
	if _, err := os.Lstat(filepath.Join(disk, atrest.MarkerName)); errors.Is(err, fs.ErrNotExist) {
		if err := n.createDirLocked(disk, name); err != nil {
			return err
		}
	}
	base := filepath.Base(disk)
	if idx[base] != name {
		return n.addIndexEntryLocked(parent, base, name)
	}
	return nil
}

// childDiskNameLocked returns the on-disk name for one component, preferring
// the sealed index and falling back to a legacy plaintext entry when mustExist.
func (n *Namespace) childDiskNameLocked(dir, name string, mustExist bool) (string, error) {
	dirID, idx, err := n.readMetaLocked(dir)
	if err != nil {
		return "", err
	}
	digest := atrest.DiskName(n.nameKey, dirID, name)
	if _, ok := idx[digest]; ok {
		return digest, nil
	}
	if !mustExist {
		// New writes always get a digest, even beside a legacy plaintext twin.
		return digest, nil
	}
	// Legacy plaintext name: readable until the migration encrypts it.
	if _, err := os.Lstat(filepath.Join(dir, name)); err == nil {
		return name, nil
	}
	return "", fmt.Errorf("%w: %s", fs.ErrNotExist, name)
}

// createDirLocked writes the marker and an empty index for a directory.
func (n *Namespace) createDirLocked(dir, name string) error {
	dirID, err := atrest.NewDirID()
	if err != nil {
		return err
	}
	marker, err := atrest.SealMarker(n.scopeKey, dirID, name)
	if err != nil {
		return err
	}
	if err := writeAtomic(filepath.Join(dir, atrest.MarkerName), marker); err != nil {
		return err
	}
	return n.writeIndexLocked(dir, map[string]string{})
}

// readMetaLocked reads and authenticates a directory's marker and index.
func (n *Namespace) readMetaLocked(dir string) ([16]byte, map[string]string, error) {
	rawMarker, err := os.ReadFile(filepath.Join(dir, atrest.MarkerName))
	if err != nil {
		return [16]byte{}, nil, fmt.Errorf("atrestfs: marker for %q: %w", dir, err)
	}
	dirID, _, err := atrest.OpenMarker(n.scopeKey, rawMarker)
	if err != nil {
		return [16]byte{}, nil, err
	}
	rawIndex, err := os.ReadFile(filepath.Join(dir, atrest.IndexName))
	if errors.Is(err, fs.ErrNotExist) {
		return dirID, map[string]string{}, nil
	}
	if err != nil {
		return [16]byte{}, nil, err
	}
	idx, err := atrest.OpenIndex(n.scopeKey, rawIndex)
	return dirID, idx, err
}

// addIndexEntryLocked records digest → name in a directory index.
func (n *Namespace) addIndexEntryLocked(dir, digest, name string) error {
	_, idx, err := n.readMetaLocked(dir)
	if err != nil {
		return err
	}
	if idx[digest] == name {
		return nil
	}
	idx[digest] = name
	return n.writeIndexLocked(dir, idx)
}

// dropIndexEntryLocked removes digest from a directory index.
func (n *Namespace) dropIndexEntryLocked(dir, digest string) error {
	_, idx, err := n.readMetaLocked(dir)
	if err != nil {
		return err
	}
	if _, ok := idx[digest]; !ok {
		return nil
	}
	delete(idx, digest)
	return n.writeIndexLocked(dir, idx)
}

// writeIndexLocked seals and atomically replaces the directory index.
func (n *Namespace) writeIndexLocked(dir string, idx map[string]string) error {
	raw, err := atrest.SealIndex(n.scopeKey, idx)
	if err != nil {
		return err
	}
	return writeAtomic(filepath.Join(dir, atrest.IndexName), raw)
}

// tempPrefix marks in-flight marker/index writes, filtered from listings.
const tempPrefix = ".jackui-atrest-"

// randomSuffix returns a short random hex suffix for staging names.
func randomSuffix() (string, error) {
	var b [8]byte
	if _, err := rand.Read(b[:]); err != nil {
		return "", err
	}
	return hex.EncodeToString(b[:]), nil
}

// writeAtomic writes data to path via a temporary file and a rename, so a crash
// never leaves a half-written marker or index.
func writeAtomic(path string, data []byte) error {
	tmp, err := os.CreateTemp(filepath.Dir(path), tempPrefix+"*")
	if err != nil {
		return err
	}
	tmpName := tmp.Name()
	defer func() { _ = os.Remove(tmpName) }()
	if _, err := tmp.Write(data); err != nil {
		_ = tmp.Close()
		return err
	}
	if err := tmp.Sync(); err != nil {
		_ = tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	return os.Rename(tmpName, path)
}

// cleanRel validates and normalizes a relative path.
func cleanRel(rel string) (string, error) {
	rel = strings.TrimSpace(strings.ReplaceAll(rel, "\\", "/"))
	rel = strings.Trim(rel, "/")
	if rel == "" || rel == "." {
		return "", nil
	}
	for _, part := range strings.Split(rel, "/") {
		if err := atrest.ValidateName(part); err != nil {
			return "", err
		}
	}
	return rel, nil
}

// splitRel splits a cleaned relative path.
func splitRel(clean string) []string {
	if clean == "" {
		return nil
	}
	return strings.Split(clean, "/")
}
