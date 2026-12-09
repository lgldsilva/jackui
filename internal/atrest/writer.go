package atrest

import (
	"errors"
	"fmt"
	"io"
	"sync"
)

// ErrBroken reports a writer used after a failed write. Once a seal or disk
// write fails the writer refuses further work: silently continuing could mark a
// piece complete over bytes that never became durable.
var ErrBroken = errors.New("atrest: writer is broken")

// ContainerWriter is the file handle a Writer needs. os.File satisfies it.
// Truncate creates the sparse unit grid up front, so a download does not look
// like a short file while pieces are still in flight.
type ContainerWriter interface {
	io.WriterAt
	io.ReaderAt
	Truncate(size int64) error
	Sync() error
}

// Writer seals plaintext into a container, in place, as chunks arrive in any
// order. Units fully written are sealed on Flush/FlushUnits; a partial unit
// stays in memory (never on the encrypted mount as plaintext) until the missing
// bytes arrive or the writer is closed.
type Writer struct {
	w   ContainerWriter
	h   Header
	key [KeySize]byte

	mu      sync.Mutex
	pending map[int64]*unitState
	broken  error
}

// Create starts a new container of plaintextSize bytes: it writes the header
// and extends the file to its final ciphertext size. scopeKey seals the file
// key; a nil fileKey generates one.
func Create(w ContainerWriter, plaintextSize int64, scopeKey, fileKey []byte) (*Writer, error) {
	h, err := NewHeader(plaintextSize, UnitSize)
	if err != nil {
		return nil, err
	}
	if len(fileKey) == 0 {
		fileKey, err = NewKey()
		if err != nil {
			return nil, err
		}
	}
	raw, err := MarshalHeader(h, scopeKey, fileKey)
	if err != nil {
		return nil, err
	}
	if _, err := w.WriteAt(raw, 0); err != nil {
		return nil, fmt.Errorf("atrest: write header: %w", err)
	}
	if err := w.Truncate(CiphertextSize(h.PlaintextSize, h.UnitSize)); err != nil {
		return nil, fmt.Errorf("atrest: size container: %w", err)
	}
	return newWriter(w, h, fileKey), nil
}

// OpenWriter continues an existing container. It is the resume path: a restart
// mid-download must merge new pieces into units that are already sealed, not
// recreate the file.
func OpenWriter(w ContainerWriter, scopeKey []byte) (*Writer, error) {
	raw := make([]byte, HeaderSize)
	if _, err := io.ReadFull(io.NewSectionReader(w, 0, HeaderSize), raw); err != nil {
		return nil, fmt.Errorf("%w: %v", ErrFormat, err)
	}
	h, err := ParseHeader(raw)
	if err != nil {
		return nil, err
	}
	key, err := UnwrapFileKey(raw, scopeKey)
	if err != nil {
		return nil, err
	}
	return newWriter(w, h, key[:]), nil
}

// newWriter assembles the writer around an already-created or opened file.
func newWriter(w ContainerWriter, h Header, fileKey []byte) *Writer {
	wr := &Writer{w: w, h: h, pending: make(map[int64]*unitState)}
	copy(wr.key[:], fileKey)
	return wr
}

// Header returns the container header (identity, size, unit size).
func (wr *Writer) Header() Header { return wr.h }

// FileID is the stable identity of the container being written.
func (wr *Writer) FileID() [FileIDSize]byte { return wr.h.FileID }

// WriteAt merges p into the container at plaintext offset off. Bytes are sealed
// only when their unit is complete; until then they live in memory, never on
// the mount.
func (wr *Writer) WriteAt(p []byte, off int64) (int, error) {
	if off < 0 || off+int64(len(p)) > wr.h.PlaintextSize {
		return 0, ErrBounds
	}
	if len(p) == 0 {
		return 0, nil
	}
	wr.mu.Lock()
	defer wr.mu.Unlock()
	if wr.broken != nil {
		return 0, wr.broken
	}
	var done int64
	for done < int64(len(p)) {
		cur := off + done
		idx := cur / wr.h.UnitSize
		within := cur % wr.h.UnitSize
		n := wr.h.UnitSize - within
		if rest := int64(len(p)) - done; n > rest {
			n = rest
		}
		st, err := wr.stateLocked(idx)
		if err != nil {
			return int(done), err
		}
		st.writeAt(p[done:done+n], within)
		done += n
	}
	return int(done), nil
}

// stateLocked returns the buffer for unit idx, loading it from disk when the
// unit is already sealed (a failed piece is written again, and its plaintext
// must be merged, not overwritten).
func (wr *Writer) stateLocked(idx int64) (*unitState, error) {
	if st, ok := wr.pending[idx]; ok {
		return st, nil
	}
	st := &unitState{buf: make([]byte, wr.h.UnitSize)}
	loaded, err := wr.loadSealedLocked(idx, st.buf)
	if err != nil {
		return nil, err
	}
	if loaded {
		// The loaded bytes are all present: record them so a later flush
		// re-seals the unit (with a fresh nonce) instead of treating it as
		// partial.
		st.have = []span{{0, UnitPlainLen(idx, wr.h.PlaintextSize, wr.h.UnitSize)}}
	}
	wr.pending[idx] = st
	return st, nil
}

// loadSealedLocked decrypts an existing unit back into buf. A missing or
// never-written unit (sparse zeros) reports false: the caller starts empty.
func (wr *Writer) loadSealedLocked(idx int64, buf []byte) (bool, error) {
	size := wr.h.UnitSize + NonceSize + TagSize
	ct := make([]byte, size)
	if _, err := io.ReadFull(io.NewSectionReader(wr.w, UnitOffset(idx, wr.h.UnitSize), size), ct); err != nil {
		if errors.Is(err, io.EOF) || errors.Is(err, io.ErrUnexpectedEOF) {
			return false, nil
		}
		return false, fmt.Errorf("atrest: read sealed unit %d: %w", idx, err)
	}
	if allZero(ct) {
		return false, nil
	}
	plain, err := OpenUnit(wr.key[:], ct, nil)
	if err != nil {
		return false, err
	}
	copy(buf, plain)
	return true, nil
}

// Flush seals every complete pending unit and syncs the file.
func (wr *Writer) Flush() error {
	wr.mu.Lock()
	defer wr.mu.Unlock()
	if err := wr.sealCompleteLocked(0, -1); err != nil {
		return err
	}
	return wr.syncLocked()
}

// FlushUnits seals the complete units in [first,last] and syncs. It is the
// durability point behind a piece completion: after it returns nil, the bytes
// covered by those units are on disk and sealed.
func (wr *Writer) FlushUnits(first, last int64) error {
	wr.mu.Lock()
	defer wr.mu.Unlock()
	if err := wr.sealCompleteLocked(first, last); err != nil {
		return err
	}
	return wr.syncLocked()
}

// SealRange is the defensive completion gate for a byte range of one file: it
// seals every unit fully covered by the range and fails when such a unit is
// missing. Boundary units — a unit the range only partly covers because the
// torrent piece ends inside it — stay pending: they belong to the next piece
// too, and refusing here would make every multi-file torrent with a piece
// straddling a unit boundary unmarkable.
func (wr *Writer) SealRange(off, length int64) error {
	if off < 0 || length < 0 || off+length > wr.h.PlaintextSize {
		return ErrBounds
	}
	wr.mu.Lock()
	defer wr.mu.Unlock()
	if length == 0 {
		return wr.syncLocked()
	}
	end := off + length
	unitSize := wr.h.UnitSize
	for idx := off / unitSize; idx <= (end-1)/unitSize; idx++ {
		unitStart := idx * unitSize
		unitLen := UnitPlainLen(idx, wr.h.PlaintextSize, unitSize)
		required := unitStart >= off && unitStart+unitLen <= end
		if st, pending := wr.pending[idx]; pending {
			if st.complete(unitLen) {
				if err := wr.sealLocked(idx, st); err != nil {
					return err
				}
				delete(wr.pending, idx)
				continue
			}
			if required {
				return fmt.Errorf("%w: unit %d", ErrIncomplete, idx)
			}
			continue
		}
		if !required {
			continue
		}
		sealed, err := wr.unitSealed(idx)
		if err != nil {
			return err
		}
		if !sealed {
			return fmt.Errorf("%w: unit %d missing", ErrIncomplete, idx)
		}
	}
	return wr.syncLocked()
}

// unitSealed reports whether unit idx has ciphertext on disk (a sparse zero
// region means never written). It does not validate the tag; the reader does.
func (wr *Writer) unitSealed(idx int64) (bool, error) {
	size := wr.h.UnitSize + NonceSize + TagSize
	ct := make([]byte, size)
	if _, err := io.ReadFull(io.NewSectionReader(wr.w, UnitOffset(idx, wr.h.UnitSize), size), ct); err != nil {
		if errors.Is(err, io.EOF) || errors.Is(err, io.ErrUnexpectedEOF) {
			return false, nil
		}
		return false, err
	}
	return !allZero(ct), nil
}

// sealCompleteLocked seals complete units in the inclusive range; last < 0
// means every pending unit.
func (wr *Writer) sealCompleteLocked(first, last int64) error {
	for idx, st := range wr.pending {
		if idx < first || (last >= 0 && idx > last) {
			continue
		}
		if !st.complete(UnitPlainLen(idx, wr.h.PlaintextSize, wr.h.UnitSize)) {
			continue
		}
		if err := wr.sealLocked(idx, st); err != nil {
			return err
		}
		delete(wr.pending, idx)
	}
	return nil
}

// sealLocked encrypts one unit and writes it at its offset. A failure marks the
// writer broken: continuing could let anacrolix mark a piece complete over
// missing bytes.
func (wr *Writer) sealLocked(idx int64, st *unitState) error {
	ct, err := SealUnit(wr.key[:], st.buf)
	if err != nil {
		return wr.fail(err)
	}
	if _, err := wr.w.WriteAt(ct, UnitOffset(idx, wr.h.UnitSize)); err != nil {
		return wr.fail(fmt.Errorf("atrest: write unit %d: %w", idx, err))
	}
	return nil
}

func (wr *Writer) syncLocked() error {
	if err := wr.w.Sync(); err != nil {
		return wr.fail(fmt.Errorf("atrest: sync: %w", err))
	}
	return nil
}

// fail records the first fatal error; later calls return it unchanged.
func (wr *Writer) fail(err error) error {
	if wr.broken == nil {
		wr.broken = fmt.Errorf("%w: %v", ErrBroken, err)
	}
	return wr.broken
}

// Close seals what is complete, drops incomplete units (they were never
// durable and their pieces were never marked complete) and syncs. Dropping is
// intentional: a streaming torrent is routinely dropped mid-download, and
// treating that as an error would hide the real failures in logs.
func (wr *Writer) Close() error {
	wr.mu.Lock()
	defer wr.mu.Unlock()
	if wr.broken != nil {
		return wr.broken
	}
	if err := wr.sealCompleteLocked(0, -1); err != nil {
		return err
	}
	wr.pending = make(map[int64]*unitState)
	return wr.syncLocked()
}
