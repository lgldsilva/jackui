package atreststorage

import (
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"sync"

	"github.com/lgldsilva/jackui/internal/atrest"
)

// fileHandle owns the two handles one container needs: a writer for the pieces
// arriving now and a reader for playback, seeding and verification. They are
// separate os.File handles because ReadAt and WriteAt are positional and the
// kernel serialises them independently; the mutex only guards the lazy setup
// and the writer's shared state.
type fileHandle struct {
	base string
	path string
	size int64
	key  []byte

	mu sync.Mutex
	wf *os.File
	w  *atrest.Writer
	rf *os.File
	r  *atrest.Reader
}

// writeAt merges bytes into the container at file offset off.
func (h *fileHandle) writeAt(p []byte, off int64) (int, error) {
	h.mu.Lock()
	defer h.mu.Unlock()
	w, err := h.openWriterLocked()
	if err != nil {
		return 0, err
	}
	n, err := w.WriteAt(p, off)
	if h.r != nil {
		h.r.Invalidate()
	}
	return n, err
}

// openWriterLocked creates the container on first write and resumes it when the
// file already exists (restart mid-download, or a piece re-written after a bad
// hash check).
func (h *fileHandle) openWriterLocked() (*atrest.Writer, error) {
	if h.w != nil {
		return h.w, nil
	}
	if err := h.ensureSafePathLocked(); err != nil {
		return nil, err
	}
	// The torrent's directory tree is not created by os.OpenFile; the plaintext
	// storage creates it on first write and so must this one.
	if err := os.MkdirAll(filepath.Dir(h.path), 0o755); err != nil {
		return nil, fmt.Errorf("atreststorage: mkdir for %s: %w", h.path, err)
	}
	f, err := openNoSymlink(h.path, os.O_RDWR|os.O_CREATE, 0o644)
	if err != nil {
		return nil, fmt.Errorf("atreststorage: open %s: %w", h.path, err)
	}
	st, err := f.Stat()
	if err != nil {
		_ = f.Close()
		return nil, err
	}
	var w *atrest.Writer
	if st.Size() == 0 {
		w, err = atrest.Create(f, h.size, h.key, nil)
	} else {
		w, err = atrest.OpenWriter(f, h.key)
		if err == nil && w.Header().PlaintextSize != h.size {
			err = fmt.Errorf("%w: %s", ErrSizeMismatch, h.path)
		}
	}
	if err != nil {
		_ = f.Close()
		return nil, err
	}
	h.wf, h.w = f, w
	return w, nil
}

// readAt reads plaintext at file offset off. A file that no piece has written
// yet reads as EOF, the same contract the plaintext file storage gives
// anacrolix for a missing file.
func (h *fileHandle) readAt(p []byte, off int64) (int, error) {
	h.mu.Lock()
	defer h.mu.Unlock()
	// Read-your-writes: anacrolix reads chunks back to hash a piece and to
	// stream a torrent that is still downloading, before the unit is sealed.
	if h.w != nil {
		return h.w.ReadAt(p, off)
	}
	r, err := h.openReaderLocked()
	if err != nil {
		return 0, err
	}
	if r == nil {
		return 0, io.EOF
	}
	return r.ReadAt(p, off)
}

// openReaderLocked opens the decrypted view, returning nil when the container
// does not exist yet.
func (h *fileHandle) openReaderLocked() (*atrest.Reader, error) {
	if h.r != nil {
		return h.r, nil
	}
	if err := h.ensureSafePathLocked(); err != nil {
		return nil, err
	}
	f, err := openNoSymlink(h.path, os.O_RDONLY, 0)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("atreststorage: open %s: %w", h.path, err)
	}
	raw := make([]byte, atrest.HeaderSize)
	if _, err := f.ReadAt(raw, 0); err != nil {
		_ = f.Close()
		return nil, fmt.Errorf("atreststorage: header %s: %w", h.path, err)
	}
	hdr, err := atrest.ParseHeader(raw)
	if err != nil {
		_ = f.Close()
		return nil, err
	}
	key, err := atrest.UnwrapFileKey(raw, h.key)
	if err != nil {
		_ = f.Close()
		return nil, err
	}
	if hdr.PlaintextSize != h.size {
		_ = f.Close()
		return nil, fmt.Errorf("%w: %s", ErrSizeMismatch, h.path)
	}
	h.rf = f
	h.r = atrest.NewReader(f, hdr, key)
	return h.r, nil
}

// unitsPresent reports whether the container exists, matches this file and
// holds sealed ciphertext for the first and last unit of [off, off+length).
// Sampling the two ends keeps the check at two small reads per segment, which
// is what lets anacrolix ask for completion freely; a never-written unit is a
// sparse hole and reads as zeros, which a random nonce cannot be.
func (h *fileHandle) unitsPresent(off, length int64) bool {
	h.mu.Lock()
	defer h.mu.Unlock()
	var (
		ra  io.ReaderAt
		hdr atrest.Header
	)
	if h.w != nil {
		ra, hdr = h.wf, h.w.Header()
	} else {
		r, err := h.openReaderLocked()
		if err != nil || r == nil {
			return false
		}
		ra, hdr = h.rf, r.Header()
	}
	if length <= 0 {
		return true
	}
	first, last := off/hdr.UnitSize, (off+length-1)/hdr.UnitSize
	return unitHasCiphertext(ra, first, hdr.UnitSize) && unitHasCiphertext(ra, last, hdr.UnitSize)
}

// unitHasCiphertext reads unit idx's nonce: all zeros means never sealed.
func unitHasCiphertext(ra io.ReaderAt, idx, unitSize int64) bool {
	nonce := make([]byte, atrest.NonceSize)
	if _, err := ra.ReadAt(nonce, atrest.UnitOffset(idx, unitSize)); err != nil {
		return false
	}
	for _, b := range nonce {
		if b != 0 {
			return true
		}
	}
	return false
}

// sealRange seals the units fully covered by a file byte range and refuses to
// report success when one of them is missing. It is called before a piece is
// marked complete.
func (h *fileHandle) sealRange(off, length int64) error {
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.w == nil {
		// No write handle: the container exists only if a previous run wrote it.
		// Refuse a missing one before creating directories or a header, so a
		// failed completion never leaves an empty container behind.
		if _, err := os.Lstat(h.path); errors.Is(err, fs.ErrNotExist) {
			return fmt.Errorf("%w: %q was never written", atrest.ErrIncomplete, h.path)
		}
		if _, err := h.openWriterLocked(); err != nil {
			return err
		}
	}
	if err := h.w.SealRange(off, length); err != nil {
		return err
	}
	ok, err := h.w.BytesDurable(off, length)
	if err != nil {
		return err
	}
	if !ok {
		return fmt.Errorf("atreststorage: range %d+%d is not durable", off, length)
	}
	return nil
}

// ensureSafePathLocked re-walks the layout on EVERY open: a symlink planted
// after OpenTorrent (or after a CloseWriters) must not redirect reads or writes
// outside the mount. Opens are rare, so the walk costs nothing worth caching.
func (h *fileHandle) ensureSafePathLocked() error {
	if h.base != "" {
		return rejectSymlinkedComponents(h.base, h.path)
	}
	return nil
}

// sameFileCheck refuses a handle whose inode is not the path itself, closing it
// so nothing can be written through a swapped link.
func sameFileCheck(f *os.File, path string) (*os.File, error) {
	fi, statErr := f.Stat()
	li, linkErr := os.Lstat(path)
	if statErr != nil || linkErr != nil || li.Mode()&os.ModeSymlink != 0 || !os.SameFile(fi, li) {
		_ = f.Close()
		return nil, fmt.Errorf("%w: %q", ErrLayout, path)
	}
	return f, nil
}

// ensureContainer opens and closes the writer once, which creates the container
// (header plus final size) without keeping a handle open.
func (h *fileHandle) ensureContainer() error {
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.w != nil || h.wf != nil {
		return nil
	}
	if _, err := h.openWriterLocked(); err != nil {
		return err
	}
	return h.closeWriterLocked()
}

// closeWriter releases only the write side, keeping reads alive for seeding.
func (h *fileHandle) closeWriter() error {
	h.mu.Lock()
	defer h.mu.Unlock()
	return h.closeWriterLocked()
}

// closeWriterLocked is closeWriter with the mutex already held.
func (h *fileHandle) closeWriterLocked() error {
	if h.w == nil {
		return nil
	}
	err := h.w.Close()
	h.w = nil
	if h.wf != nil {
		err = errors.Join(err, h.wf.Close())
		h.wf = nil
	}
	// The writer may have sealed bytes the cached reader never saw.
	if h.r != nil {
		h.r.Invalidate()
	}
	return err
}

// close flushes and releases both handles.
func (h *fileHandle) close() error {
	h.mu.Lock()
	defer h.mu.Unlock()
	var errs []error
	if h.w != nil {
		errs = append(errs, h.w.Close())
	}
	h.w = nil
	if h.wf != nil {
		errs = append(errs, h.wf.Close())
		h.wf = nil
	}
	if h.rf != nil {
		errs = append(errs, h.rf.Close())
		h.rf = nil
	}
	h.r = nil
	return errors.Join(errs...)
}
