package atrest

import (
	"errors"
	"fmt"
	"io"
)

// SealRange makes every byte of a file's [off, off+length) durable: it seals
// each unit intersecting the range and fsyncs. MarkComplete calls it, so a
// completed piece can never depend on bytes that only ever lived in memory.
//
// A PARTIALLY written unit (pending) is sealed with zero padding for bytes that
// have not arrived yet; a later write loads it back, merges and re-seals with a
// fresh nonce (stateLocked). A unit the range covers that was never written is
// ErrIncomplete: zero-padding that would record a hole as data. The engine only
// reaches MarkComplete after its hash check read the piece back, so its flows
// never take that branch.
func (wr *Writer) SealRange(off, length int64) error {
	if off < 0 || length < 0 || off+length > wr.h.PlaintextSize {
		return ErrBounds
	}
	wr.mu.Lock()
	defer wr.mu.Unlock()
	if wr.broken != nil {
		return wr.broken
	}
	if length > 0 {
		end := off + length
		last := (end - 1) / wr.h.UnitSize
		for idx := off / wr.h.UnitSize; idx <= last; idx++ {
			if err := wr.sealRangeUnitLocked(idx, off, end); err != nil {
				return err
			}
		}
	}
	return wr.syncLocked()
}

// sealRangeUnitLocked seals one unit intersecting [off, end) for SealRange. A
// pending unit must cover its part of the range; a unit with nothing pending
// must already be sealed. Caller holds wr.mu.
func (wr *Writer) sealRangeUnitLocked(idx, off, end int64) error {
	st, ok := wr.pending[idx]
	if !ok {
		// Already sealed (resume, or a boundary unit completed by an earlier
		// piece) is fine; never written is a hole and must not be recorded as
		// complete data.
		sealed, err := wr.unitSealed(idx)
		if err != nil {
			return err
		}
		if !sealed {
			return fmt.Errorf("%w: unit %d was never written", ErrIncomplete, idx)
		}
		return nil
	}
	unitStart := idx * wr.h.UnitSize
	unitLen := UnitPlainLen(idx, wr.h.PlaintextSize, wr.h.UnitSize)
	from := max(0, off-unitStart)
	to := min(unitLen, end-unitStart)
	if !st.covers(from, to) {
		return fmt.Errorf("%w: unit %d has a hole inside the range", ErrIncomplete, idx)
	}
	if err := wr.sealLocked(idx, st); err != nil {
		return err
	}
	delete(wr.pending, idx)
	return nil
}

// BytesDurable reports whether every unit intersecting [off, off+length) has
// ciphertext on disk. It is a cheap presence check for callers that want to
// assert durability without re-reading the plaintext.
func (wr *Writer) BytesDurable(off, length int64) (bool, error) {
	if off < 0 || length < 0 || off+length > wr.h.PlaintextSize {
		return false, ErrBounds
	}
	wr.mu.Lock()
	defer wr.mu.Unlock()
	if length == 0 {
		return true, nil
	}
	last := (off + length - 1) / wr.h.UnitSize
	for idx := off / wr.h.UnitSize; idx <= last; idx++ {
		if _, pending := wr.pending[idx]; pending {
			return false, nil
		}
		sealed, err := wr.unitSealed(idx)
		if err != nil {
			return false, err
		}
		if !sealed {
			return false, nil
		}
	}
	return true, nil
}

// UnitsSealed reports whether every unit of the container has ciphertext on
// disk. Recovery tools use it to refuse a container whose holes would decrypt
// as zeros and pass for data.
func UnitsSealed(ra io.ReaderAt, h Header) (bool, error) {
	units := UnitCount(h.PlaintextSize, h.UnitSize)
	size := h.UnitSize + NonceSize + TagSize
	buf := make([]byte, size)
	for idx := int64(0); idx < units; idx++ {
		if _, err := io.ReadFull(io.NewSectionReader(ra, UnitOffset(idx, h.UnitSize), size), buf); err != nil {
			if errors.Is(err, io.EOF) || errors.Is(err, io.ErrUnexpectedEOF) {
				return false, nil
			}
			return false, err
		}
		if allZero(buf) {
			return false, nil
		}
	}
	return true, nil
}

// UnitsWritten is UnitsSealed reading only each unit's nonce: 12 bytes per
// 16 KiB unit instead of the whole ciphertext, for checks that run on every
// completion of a multi-gigabyte file. A sealed unit's nonce is random, so an
// all-zero nonce is a hole; the tags are still checked by every read.
func UnitsWritten(ra io.ReaderAt, h Header) (bool, error) {
	units := UnitCount(h.PlaintextSize, h.UnitSize)
	nonce := make([]byte, NonceSize)
	for idx := int64(0); idx < units; idx++ {
		if _, err := ra.ReadAt(nonce, UnitOffset(idx, h.UnitSize)); err != nil {
			if errors.Is(err, io.EOF) || errors.Is(err, io.ErrUnexpectedEOF) {
				return false, nil
			}
			return false, err
		}
		if allZero(nonce) {
			return false, nil
		}
	}
	return true, nil
}

// unitSealed reports whether unit idx has ciphertext on disk (a sparse zero
// region means never written). It does not validate the tag; the reader does.
func (wr *Writer) unitSealed(idx int64) (bool, error) {
	size := wr.h.UnitSize + NonceSize + TagSize
	ct := make([]byte, size)
	_, err := io.ReadFull(io.NewSectionReader(wr.w, UnitOffset(idx, wr.h.UnitSize), size), ct)
	if err != nil {
		if errors.Is(err, io.EOF) || errors.Is(err, io.ErrUnexpectedEOF) {
			return false, nil
		}
		return false, err
	}
	return !allZero(ct), nil
}
