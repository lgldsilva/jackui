// Package encmigrate converts an existing plaintext mount into an encrypted
// one: every plaintext file is rewritten as an at-rest container under its
// protected name, verified, and only then is the plaintext source removed.
// Directory names are protected by the namespace as the encrypted tree is
// created; empty legacy directories are removed at the end.
//
// The job is idempotent and crash-safe. A file is written to a staging name,
// fsynced and verified (SHA-256 of the source vs the decrypted container)
// before the namespace publishes its index entry and renames it into place.
// A crash leaves either the plaintext source authoritative or a staging file
// that the next run reclaims; a container is never listed before it is valid.
package encmigrate

import (
	"bytes"
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/lgldsilva/jackui/internal/atrest"
	"github.com/lgldsilva/jackui/internal/atrestfs"
)

// Progress is the job's observable state; the admin UI renders it directly.
type Progress struct {
	FilesTotal int64
	FilesDone  int64
	BytesTotal int64
	BytesDone  int64
	Current    string
}

// chunkSize bounds the plaintext read per WriteAt; the writer merges them into
// 16 KiB units and seals on completion.
const chunkSize = 1 << 20

// Run migrates every plaintext file under root. Calling it again after a crash
// (or after completion) resumes safely: containers are recognised by the
// container magic and already-migrated sources are gone.
//
// A file that fails to migrate is reported and the run moves on to the next.
// A DAMAGED container found while scanning (magic present, header unreadable)
// stops the run before anything is migrated: the scan cannot tell it from
// plaintext safely, and guessing would risk sealing ciphertext twice.
func Run(ctx context.Context, ns *atrestfs.Namespace, root string, scopeKey []byte, progress func(Progress)) error {
	if ns == nil {
		return errors.New("encmigrate: nil namespace")
	}
	if progress == nil {
		progress = func(Progress) {
			// The caller did not ask for progress reports.
		}
	}
	if err := removeStaging(root); err != nil {
		return err
	}
	files, dirRels, totalBytes, err := scan(ctx, root)
	if err != nil {
		return err
	}
	state := Progress{FilesTotal: int64(len(files)), BytesTotal: totalBytes}
	progress(state)
	var failures []error
	for _, rel := range files {
		if err := ctx.Err(); err != nil {
			return err
		}
		state.Current = rel
		progress(state)
		n, err := migrateFile(ctx, root, ns, scopeKey, rel, progress, &state)
		if err != nil {
			// One file that fails to migrate must not strand the rest.
			failures = append(failures, &fileError{rel: rel, err: err})
			continue
		}
		state.FilesDone++
		state.BytesDone += n
	}
	state.Current = ""
	progress(state)
	if err := adoptEmptyDirs(ns, root, dirRels); err != nil {
		failures = append(failures, err)
	}
	return errors.Join(failures...)
}

// CountLegacy reports how many plaintext files (and bytes) are left under
// root, the "legacy" count the admin UI shows before and during a migration.
func CountLegacy(ctx context.Context, root string) (files, bytes int64, err error) {
	list, _, total, err := scan(ctx, root)
	if err != nil {
		return 0, 0, err
	}
	return int64(len(list)), total, nil
}

// scan collects the plaintext files and directories to migrate. Containers,
// namespace metadata and staging leftovers are skipped.
func scan(ctx context.Context, root string) (files []string, dirs []string, bytes int64, err error) {
	var st scanState
	err = filepath.WalkDir(root, func(path string, d fs.DirEntry, walkErr error) error {
		if walkErr != nil {
			return walkErr
		}
		if cerr := ctx.Err(); cerr != nil {
			return cerr
		}
		return st.visit(root, path, d)
	})
	return st.files, st.dirs, st.bytes, err
}

// scanState accumulates one scan.
type scanState struct {
	files, dirs []string
	bytes       int64
}

// visit records one walked entry.
func (s *scanState) visit(root, path string, d fs.DirEntry) error {
	if d.IsDir() {
		if path == root {
			return nil
		}
		rel, err := filepath.Rel(root, path)
		if err == nil {
			s.dirs = append(s.dirs, rel)
		}
		return err
	}
	plain, size, err := plaintextCandidate(path, d)
	if err != nil || !plain {
		return err
	}
	rel, err := filepath.Rel(root, path)
	if err != nil {
		return err
	}
	s.files = append(s.files, rel)
	s.bytes += size
	return nil
}

// plaintextCandidate reports whether a walked entry is a plaintext file to
// migrate, and its size. Only regular files: symlinks, FIFOs and devices must
// never be opened (a FIFO would block Pause forever, a symlink could pull
// outside data into the mount and then remove the link).
func plaintextCandidate(path string, d fs.DirEntry) (bool, int64, error) {
	if !d.Type().IsRegular() || skipEntry(d.Name()) {
		return false, 0, nil
	}
	enc, size, err := isContainer(path)
	if err != nil {
		return false, 0, err
	}
	return !enc, size, nil
}

// skipEntry reports namespace metadata and staging leftovers.
func skipEntry(name string) bool {
	return name == atrest.MarkerName || name == atrest.IndexName ||
		strings.HasPrefix(name, ".jackui-atrest-") || atrestfs.IsStaging(name)
}

// isContainer reports whether path already holds a container and its plaintext
// size.
func isContainer(path string) (bool, int64, error) {
	f, err := os.Open(path)
	if err != nil {
		return false, 0, err
	}
	defer f.Close()
	head := make([]byte, len(atrest.Magic))
	if _, err := io.ReadFull(f, head); err != nil {
		if errors.Is(err, io.EOF) || errors.Is(err, io.ErrUnexpectedEOF) {
			st, serr := f.Stat()
			if serr != nil {
				return false, 0, serr
			}
			return false, st.Size(), nil
		}
		return false, 0, err
	}
	if !atrest.IsEncrypted(head) {
		st, serr := f.Stat()
		if serr != nil {
			return false, 0, serr
		}
		return false, st.Size(), nil
	}
	raw := make([]byte, atrest.HeaderSize)
	if _, err := io.ReadFull(io.NewSectionReader(f, 0, atrest.HeaderSize), raw); err != nil {
		return false, 0, fmt.Errorf("damaged container: %w", err)
	}
	h, perr := atrest.ParseHeader(raw)
	if perr != nil {
		// A magic-prefixed file that does not parse is damaged; migrating over it
		// silently would destroy evidence. Refuse instead.
		return false, 0, fmt.Errorf("damaged container: %w", perr)
	}
	return true, h.PlaintextSize, nil
}

// migrateFile converts one plaintext file and returns its size.
func migrateFile(ctx context.Context, root string, ns *atrestfs.Namespace, scopeKey []byte, rel string, progress func(Progress), state *Progress) (int64, error) {
	src := filepath.Join(root, rel)
	st, err := os.Stat(src)
	if err != nil {
		return 0, err
	}
	if mapped, rerr := ns.Resolve(rel); rerr == nil && mapped != src {
		done, err := settleExisting(ctx, src, mapped, scopeKey, st)
		if err != nil || done {
			return st.Size(), err
		}
	}
	if err := stageSealed(ctx, sealJob{ns: ns, scopeKey: scopeKey, src: src, rel: rel, size: st.Size(), progress: progress, state: state, inPlace: true, before: st}); err != nil {
		return 0, err
	}
	return st.Size(), removeUnchanged(src, st)
}

// settleExisting handles a plaintext file whose name already resolves to a
// committed container. Equal content is a crash between commit and source
// removal: finish by removing the source (done). A plaintext rewritten after
// the container was committed is the user's newer version: report not done,
// so it is sealed over the stale container (replaced only once the new one
// verifies). Anything else is a conflict and both copies stay.
func settleExisting(ctx context.Context, src, mapped string, scopeKey []byte, st os.FileInfo) (bool, error) {
	enc, size, err := isContainer(mapped)
	if err != nil {
		return false, err
	}
	if enc && size == st.Size() && verifyEqual(ctx, src, mapped, scopeKey) == nil {
		return true, removeUnchanged(src, st)
	}
	if err := ctx.Err(); err != nil {
		return false, err
	}
	cst, err := os.Stat(mapped)
	if err != nil {
		return false, err
	}
	if enc && st.ModTime().After(cst.ModTime()) {
		return false, nil
	}
	return false, errors.New("existing container does not match the plaintext file; " +
		"keep the right copy (rewrite or remove the plaintext) and resume")
}

// sealJob is one plaintext file headed for a staged container.
type sealJob struct {
	ns       *atrestfs.Namespace
	scopeKey []byte
	src, rel string
	size     int64
	progress func(Progress)
	state    *Progress
	// inPlace marks a migration of the legacy file at rel itself: its
	// removal is left to removeUnchanged.
	inPlace bool
	// before is the source's stat when the job started; a source that no
	// longer matches it is not published.
	before os.FileInfo
}

// stageSealed writes j.src into a staged container for j.rel, verifies it
// against the source and commits it. Until commit the name is not resolvable,
// so a failure or a crash never publishes a partial container.
func stageSealed(ctx context.Context, j sealJob) error {
	stage := j.ns.StageFile
	if j.inPlace {
		stage = j.ns.StageMigration
	}
	tmp, _, commit, abort, err := stage(j.rel)
	if err != nil {
		return err
	}
	defer abort()
	if err := writeContainer(ctx, j.src, tmp, j.scopeKey, j.size, j.progress, j.state); err != nil {
		return err
	}
	fault("container.written")
	stopFresh := keepFresh(tmp)
	err = verifyEqual(ctx, j.src, tmp, j.scopeKey)
	stopFresh()
	if err != nil {
		return err
	}
	fault("container.verified")
	// A run that was paused or lost its lease must not publish: another
	// runner may own the mount by now.
	if err := ctx.Err(); err != nil {
		return err
	}
	// A write that landed after the hash must not be shadowed by a container
	// of the old bytes: publish nothing and let the next run seal it.
	if err := sourceUnchanged(j.src, j.before); err != nil {
		return err
	}
	if err := commit(); err != nil {
		return err
	}
	fault("container.committed")
	return nil
}

// removeUnchanged removes the plaintext source only when it still matches the
// stat taken before hashing; a file rewritten mid-migration keeps its newer
// bytes and the run reports the conflict.
func removeUnchanged(src string, before os.FileInfo) error {
	err := sourceUnchanged(src, before)
	if errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	return os.Remove(src)
}

// errSourceChanged reports a source rewritten while it was being sealed.
var errSourceChanged = errors.New("source changed while migrating; kept for the next run")

// sourceUnchanged checks src against the stat taken before hashing.
func sourceUnchanged(src string, before os.FileInfo) error {
	if before == nil {
		return nil
	}
	now, err := os.Stat(src)
	if err != nil {
		return err
	}
	if now.Size() != before.Size() || !now.ModTime().Equal(before.ModTime()) {
		return errSourceChanged
	}
	return nil
}

// keepFresh bumps a staging file's mtime while it is only being read
// (verification of a large file can outlast stagingGrace), so a concurrent
// run never reclaims it as abandoned. The returned stop waits for the bumper.
func keepFresh(tmp string) (stop func()) {
	every := stagingGrace / 4
	if every <= 0 {
		return func() {}
	}
	done, exited := make(chan struct{}), make(chan struct{})
	go func() {
		defer close(exited)
		t := time.NewTicker(every)
		defer t.Stop()
		for {
			select {
			case <-done:
				return
			case now := <-t.C:
				_ = os.Chtimes(tmp, now, now)
			}
		}
	}()
	return func() { close(done); <-exited }
}

// writeContainer streams src into a new container at dst. The container's
// close error is part of the result: it is committed right after, so a failed
// final flush must not pass for a complete file.
func writeContainer(ctx context.Context, src, dst string, scopeKey []byte, size int64, progress func(Progress), state *Progress) error {
	in, err := os.Open(src)
	if err != nil {
		return err
	}
	defer in.Close()
	out, err := os.OpenFile(dst, os.O_RDWR|os.O_CREATE|os.O_TRUNC, 0o644)
	if err != nil {
		return err
	}
	return closeWritable(out, fillContainer(ctx, in, out, scopeKey, size, progress, state))
}

// closeWritable closes a file that was written to and joins its error with the
// work's, so neither is dropped.
func closeWritable(f io.Closer, workErr error) error {
	return errors.Join(workErr, f.Close())
}

// fillContainer writes the container header and every unit of in into out.
func fillContainer(ctx context.Context, in io.Reader, out *os.File, scopeKey []byte, size int64, progress func(Progress), state *Progress) error {
	w, err := atrest.Create(out, size, scopeKey, nil)
	if err != nil {
		return err
	}
	off, err := copyIntoContainer(ctx, in, w, progress, state)
	if err != nil {
		return err
	}
	if off != size {
		return fmt.Errorf("source changed while migrating (%d/%d bytes)", off, size)
	}
	if size > 0 {
		if err := w.SealRange(0, size); err != nil {
			return err
		}
	}
	return w.Close()
}

// copyIntoContainer streams in into w from offset 0, reporting progress after
// every chunk, and returns the bytes written.
func copyIntoContainer(ctx context.Context, in io.Reader, w *atrest.Writer, progress func(Progress), state *Progress) (int64, error) {
	buf := make([]byte, chunkSize)
	var off int64
	for {
		if err := ctx.Err(); err != nil {
			return off, err
		}
		n, rerr := in.Read(buf)
		if n > 0 {
			if _, werr := w.WriteAt(buf[:n], off); werr != nil {
				return off, werr
			}
			off += int64(n)
			fault("chunk.written")
			p := *state
			p.BytesDone += off
			progress(p)
		}
		if errors.Is(rerr, io.EOF) {
			return off, nil
		}
		if rerr != nil {
			return off, rerr
		}
	}
}

// verifyEqual compares the plaintext source with the decrypted container by
// SHA-256. A mismatch aborts before commit, so a bad write never replaces the
// source.
func verifyEqual(ctx context.Context, plainPath, containerPath string, scopeKey []byte) error {
	plainSum, err := hashPlain(ctx, plainPath)
	if err != nil {
		return err
	}
	containerSum, err := hashContainer(ctx, containerPath, scopeKey)
	if err != nil {
		return err
	}
	if !bytes.Equal(plainSum, containerSum) {
		return errors.New("verification failed: decrypted container differs from the source")
	}
	return nil
}

// hashPlain hashes the plaintext source.
func hashPlain(ctx context.Context, path string) ([]byte, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	h := sha256.New()
	if _, err := io.Copy(h, ctxReader{ctx, f}); err != nil {
		return nil, err
	}
	return h.Sum(nil), nil
}

// hashContainer hashes the decrypted view of a container.
func hashContainer(ctx context.Context, path string, scopeKey []byte) ([]byte, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	raw := make([]byte, atrest.HeaderSize)
	if _, err := io.ReadFull(io.NewSectionReader(f, 0, atrest.HeaderSize), raw); err != nil {
		return nil, err
	}
	hdr, err := atrest.ParseHeader(raw)
	if err != nil {
		return nil, err
	}
	key, err := atrest.UnwrapFileKey(raw, scopeKey)
	if err != nil {
		return nil, err
	}
	rs := atrest.NewReadSeeker(f, hdr, key, nil)
	defer rs.Close()
	h := sha256.New()
	if _, err := io.Copy(h, ctxReader{ctx, rs}); err != nil {
		return nil, err
	}
	return h.Sum(nil), nil
}

// ctxReader stops a long hash when the run is cancelled.
type ctxReader struct {
	ctx context.Context
	r   io.Reader
}

func (c ctxReader) Read(p []byte) (int, error) {
	if err := c.ctx.Err(); err != nil {
		return 0, err
	}
	return c.r.Read(p)
}

// stagingGrace is how long a staging container must have been left untouched
// before a run reclaims it. Uploads and download-completion seals stage on the
// same mount with the same name shape while they are being written, so a
// fresh one may belong to a live writer; an interrupted one ages past this.
var stagingGrace = 10 * time.Minute

// removeStaging deletes staging containers left by interrupted writes: only
// exact StageFile names (a user file merely containing ".migrating-" is data)
// that nobody has written for stagingGrace.
func removeStaging(root string) error {
	cutoff := time.Now().Add(-stagingGrace)
	return filepath.WalkDir(root, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() || !atrestfs.IsStaging(d.Name()) {
			return nil
		}
		info, err := d.Info()
		if errors.Is(err, fs.ErrNotExist) {
			return nil // committed or aborted meanwhile
		}
		if err != nil {
			return err
		}
		if info.ModTime().After(cutoff) {
			return nil
		}
		if rerr := os.Remove(path); rerr != nil && !errors.Is(rerr, fs.ErrNotExist) {
			return rerr
		}
		return nil
	})
}

// adoptEmptyDirs turns empty legacy directories into protected ones in place
// (marker + index), instead of deleting them: an empty library folder is user
// data, not a leftover.
func adoptEmptyDirs(ns *atrestfs.Namespace, root string, dirs []string) error {
	for i := len(dirs) - 1; i >= 0; i-- {
		rel := dirs[i]
		abs := filepath.Join(root, rel)
		entries, err := os.ReadDir(abs)
		if err != nil {
			if errors.Is(err, fs.ErrNotExist) {
				continue
			}
			return err
		}
		if len(entries) != 0 {
			continue
		}
		if _, err := ns.EnsureDir(rel); err != nil {
			return fmt.Errorf("%s: %w", rel, err)
		}
		fault("dir.adopted")
	}
	return nil
}
