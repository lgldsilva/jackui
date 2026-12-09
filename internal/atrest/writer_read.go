package atrest

import "io"

// ReadAt serves written bytes back through the writer. anacrolix reads chunks
// back to hash a piece and to stream a still-downloading torrent, so bytes that
// exist only in the write buffer must be visible here — otherwise every hash
// check would run over zeros and streaming would serve holes. Bytes not yet
// written read as zeros, exactly like a sparse container.
func (wr *Writer) ReadAt(p []byte, off int64) (int, error) {
	if off < 0 {
		return 0, ErrBounds
	}
	size := wr.h.PlaintextSize
	if off >= size {
		return 0, io.EOF
	}
	want := int64(len(p))
	if off+want > size {
		want = size - off
	}
	wr.mu.Lock()
	defer wr.mu.Unlock()
	if wr.broken != nil {
		return 0, wr.broken
	}
	if cap(wr.scratch) < int(wr.h.UnitSize) {
		wr.scratch = make([]byte, wr.h.UnitSize)
		wr.zeros = make([]byte, wr.h.UnitSize)
	}
	scratch, zeros := wr.scratch[:wr.h.UnitSize], wr.zeros[:wr.h.UnitSize]
	var done int64
	for done < want {
		cur := off + done
		idx := cur / wr.h.UnitSize
		within := cur % wr.h.UnitSize
		unit, err := wr.readUnitLocked(idx, scratch, zeros)
		if err != nil {
			return int(done), err
		}
		avail := UnitPlainLen(idx, size, wr.h.UnitSize) - within
		if avail <= 0 {
			break
		}
		n := want - done
		if n > avail {
			n = avail
		}
		copy(p[done:done+n], unit[within:within+n])
		done += n
	}
	if done == int64(len(p)) {
		return int(done), nil
	}
	return int(done), io.EOF
}

// readUnitLocked returns the plaintext of unit idx for ReadAt: the pending
// buffer, the sealed unit loaded into scratch, or zeros when never written.
// Caller holds wr.mu.
func (wr *Writer) readUnitLocked(idx int64, scratch, zeros []byte) ([]byte, error) {
	if st, ok := wr.pending[idx]; ok {
		return st.buf, nil
	}
	loaded, err := wr.loadSealedLocked(idx, scratch)
	if err != nil {
		return nil, err
	}
	if loaded {
		return scratch, nil
	}
	return zeros, nil
}
