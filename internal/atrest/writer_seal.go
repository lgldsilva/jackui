package atrest

import (
	"errors"
	"io"
)

// SealRange makes every byte of a file's [off, off+length) durable: it seals
// each unit intersecting the range and fsyncs. MarkComplete calls it, so a
// completed piece can never depend on bytes that only ever lived in memory.
//
// A partial unit is sealed with zero padding for bytes that have not arrived
// yet; a later write loads the sealed unit, merges into it and re-seals with a
// fresh nonce (stateLocked). The engine only marks a piece complete after its
// hash check reads the piece back through Writer.ReadAt, so zeros for missing
// bytes cannot pass as data.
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
		last := (off + length - 1) / wr.h.UnitSize
		for idx := off / wr.h.UnitSize; idx <= last; idx++ {
			st, ok := wr.pending[idx]
			if !ok {
				// Make a never-written unit durably zero too. A piece the engine
				// verified cannot hit this (its bytes were written and read back);
				// this covers the tail of a boundary unit that belongs to the next
				// piece.
				sealed, err := wr.unitSealed(idx)
				if err != nil {
					return err
				}
				if sealed {
					continue
				}
				st = &unitState{buf: make([]byte, wr.h.UnitSize)}
			}
			if err := wr.sealLocked(idx, st); err != nil {
				return err
			}
			delete(wr.pending, idx)
		}
	}
	return wr.syncLocked()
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
