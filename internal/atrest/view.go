package atrest

import (
	"crypto/cipher"
	"errors"
	"io"
	"sync"
)

// ErrBounds reports a read or write outside the container's plaintext size.
var ErrBounds = errors.New("atrest: offset outside container")

// ErrIncomplete reports a completion attempt over a unit that was never
// written. The engine's hash check normally makes this unreachable (it reads
// the piece back before MarkComplete), but the seam must keep the invariant for
// other callers: a hole is never recorded as complete data.
var ErrIncomplete = errors.New("atrest: unit range is incomplete")

// Reader is the plaintext view of a container. It implements io.ReaderAt with
// a one-unit decrypt cache: sequential playback and HLS reads hit the cache,
// random seeks cost one unit decrypt.
type Reader struct {
	ra  io.ReaderAt
	h   Header
	key [KeySize]byte

	mu     sync.Mutex
	cacheI int64
	cache  []byte
	valid  bool
	buf    []byte      // ciphertext scratch, reused across reads
	spare  []byte      // plaintext buffer the next unit decrypts into
	aead   cipher.AEAD // built once per reader, not per unit
}

// NewReader wraps ra with the parsed header and the unwrapped file key. The
// caller owns ra and must keep it open for the reader's lifetime.
func NewReader(ra io.ReaderAt, h Header, fileKey [KeySize]byte) *Reader {
	return &Reader{ra: ra, h: h, key: fileKey}
}

// Header returns the container header.
func (r *Reader) Header() Header { return r.h }

// Size is the plaintext size, which is what listings, Content-Length and Range
// must use.
func (r *Reader) Size() int64 { return r.h.PlaintextSize }

// Invalidate drops the cached unit. A writer sharing the handle calls it after
// sealing new bytes, so a read that follows never serves the pre-write state.
func (r *Reader) Invalidate() {
	r.mu.Lock()
	r.valid = false
	r.cache = nil
	r.mu.Unlock()
}

// ReadAt fills p from the container. Like os.File.ReadAt, a read that stops at
// the end returns io.EOF alongside the bytes it produced.
func (r *Reader) ReadAt(p []byte, off int64) (int, error) {
	if len(p) == 0 {
		return 0, nil
	}
	if off < 0 {
		return 0, ErrBounds
	}
	size := r.h.PlaintextSize
	if off >= size {
		return 0, io.EOF
	}
	want := int64(len(p))
	if off+want > size {
		want = size - off
	}
	var done int64
	for done < want {
		n, err := r.copyUnit(p[done:want], off+done)
		if err != nil {
			return int(done), err
		}
		if n == 0 {
			break
		}
		done += n
	}
	if done == int64(len(p)) {
		return int(done), nil
	}
	return int(done), io.EOF
}

// copyUnit copies into dst the plaintext from cur up to the end of cur's unit.
// The copy happens under the lock: unit buffers are reused, so a slice of one
// must never be read after the lock is released.
func (r *Reader) copyUnit(dst []byte, cur int64) (int64, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	unit, err := r.unitLocked(cur / r.h.UnitSize)
	if err != nil {
		return 0, err
	}
	within := cur % r.h.UnitSize
	if within >= int64(len(unit)) {
		return 0, nil
	}
	return int64(copy(dst, unit[within:])), nil
}

// unitLocked returns unit idx's plaintext, trimmed to its real length. Only one
// unit is cached; the caller's read pattern (playback, transcode, hashing) is
// sequential, so a larger cache would only hide bugs in offset math. Caller
// holds r.mu.
func (r *Reader) unitLocked(idx int64) ([]byte, error) {
	if r.valid && r.cacheI == idx {
		return trimUnit(r.cache, idx, r.h), nil
	}
	unitLen := UnitPlainLen(idx, r.h.PlaintextSize, r.h.UnitSize)
	if unitLen <= 0 {
		return nil, ErrBounds
	}
	diskLen := r.h.UnitSize + NonceSize + TagSize
	if cap(r.buf) < int(diskLen) {
		r.buf = make([]byte, diskLen)
	}
	ct := r.buf[:diskLen]
	if _, err := io.ReadFull(io.NewSectionReader(r.ra, UnitOffset(idx, r.h.UnitSize), diskLen), ct); err != nil {
		return nil, err
	}
	// A never-written unit is a hole in the sparse container: the filesystem
	// returns zeros. Zero ciphertext cannot be a valid seal (the nonce alone is
	// random), so treating it as "not downloaded yet" is exact and lets anacrolix
	// read ahead into pieces it has not requested.
	if allZero(ct) {
		z := make([]byte, unitLen)
		r.cache, r.cacheI, r.valid = z, idx, true
		return z, nil
	}
	if r.aead == nil {
		aead, err := gcm(r.key[:])
		if err != nil {
			return nil, err
		}
		r.aead = aead
	}
	if len(ct) < NonceSize+TagSize {
		return nil, ErrFormat
	}
	// Never pass the live cache as the AEAD's destination: a failed open would
	// overwrite it while valid/cacheI still describe the previous unit, and the
	// next read of that unit would serve zeros as content. Decrypt into the
	// spare buffer and swap on success.
	r.valid, r.cacheI = false, -1
	plainLen := len(ct) - NonceSize - TagSize
	if cap(r.spare) < plainLen {
		r.spare = make([]byte, plainLen)
	}
	plain, err := openUnitInto(r.aead, ct, r.spare[:plainLen], unitAAD(r.h.FileID, idx))
	if err != nil {
		return nil, err
	}
	r.spare, r.cache = r.cache, plain
	r.cacheI, r.valid = idx, true
	return trimUnit(plain, idx, r.h), nil
}

// allZero reports whether b is entirely zero bytes.
func allZero(b []byte) bool {
	for _, c := range b {
		if c != 0 {
			return false
		}
	}
	return true
}

// trimUnit slices a decrypted unit to its real plaintext length (the last unit
// is padded to a full unit on disk).
func trimUnit(buf []byte, idx int64, h Header) []byte {
	n := UnitPlainLen(idx, h.PlaintextSize, h.UnitSize)
	if int64(len(buf)) > n {
		return buf[:n]
	}
	return buf
}

// ReadSeeker adapts a Reader to the io.ReadSeekCloser handlers expect. Close
// closes the underlying handle when one was supplied; the Reader itself owns no
// resources.
type ReadSeeker struct {
	r      *Reader
	off    int64
	closer io.Closer
}

// NewReadSeeker wraps ra as a plaintext io.ReadSeekCloser. closer may be nil.
func NewReadSeeker(ra io.ReaderAt, h Header, fileKey [KeySize]byte, closer io.Closer) *ReadSeeker {
	return &ReadSeeker{r: NewReader(ra, h, fileKey), closer: closer}
}

// Read implements io.Reader.
func (s *ReadSeeker) Read(p []byte) (int, error) {
	n, err := s.r.ReadAt(p, s.off)
	s.off += int64(n)
	return n, err
}

// ReadAt implements io.ReaderAt without moving the cursor, so callers that
// probe or fingerprint content (dedup, subtitle search) can share the handle
// with a sequential reader.
func (s *ReadSeeker) ReadAt(p []byte, off int64) (int, error) {
	return s.r.ReadAt(p, off)
}

// Seek implements io.Seeker.
func (s *ReadSeeker) Seek(offset int64, whence int) (int64, error) {
	var abs int64
	switch whence {
	case io.SeekStart:
		abs = offset
	case io.SeekCurrent:
		abs = s.off + offset
	case io.SeekEnd:
		abs = s.r.Size() + offset
	default:
		return 0, ErrBounds
	}
	if abs < 0 {
		return 0, ErrBounds
	}
	s.off = abs
	return abs, nil
}

// Close implements io.Closer.
func (s *ReadSeeker) Close() error {
	if s.closer != nil {
		return s.closer.Close()
	}
	return nil
}

// Size is the plaintext size, for callers that need it without a Stat.
func (s *ReadSeeker) Size() int64 { return s.r.Size() }
