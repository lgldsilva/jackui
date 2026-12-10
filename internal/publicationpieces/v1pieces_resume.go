package publicationpieces

import (
	"crypto/sha256"
	"encoding"
	"encoding/binary"
	"fmt"
	"hash"
)

// Checkpoint is where a pass over a V1File stood: Offset target bytes
// delivered and State, the marshaled SHA-256 state (encoding.BinaryMarshaler)
// over exactly those bytes. A later pass over the SAME file resumes from it
// (ResumeAt) instead of re-reading the prefix; the digest it then observes
// covers the whole file. The prefix itself is not re-proven: a checkpoint is
// only as good as the pass that recorded it, which is why the observed
// digest is still held to a full readback of the remote revision before a
// publication closes (publicationintent's observed cycle).
type Checkpoint struct {
	Offset int64
	State  []byte
}

// sha256StateLen is the size of crypto/sha256's marshaled state: a 4-byte
// magic, the 32-byte chaining value, a 64-byte block buffer and the 8-byte
// big-endian count of bytes hashed.
const sha256StateLen = 4 + 32 + 64 + 8

// Checkpoint returns where the pass stands, with a COPY of its hash state,
// and true only for a healthy pass that delivered at least one byte: never
// before the first byte, after a failure or after Close.
func (r *V1PieceReader) Checkpoint() (Checkpoint, bool) {
	if r == nil || r.err != nil || r.next <= 0 || !r.file.valid() {
		return Checkpoint{}, false
	}
	// r.sum is always crypto/sha256's digest (NewV1PieceReader or
	// restoreSHA256), whose MarshalBinary cannot fail.
	state, _ := r.sum.(encoding.BinaryMarshaler).MarshalBinary()
	return Checkpoint{Offset: r.next, State: state}, true
}

// ResumeAt moves a FRESH pass (no byte delivered, no failure, not closed) to
// cp: the hash state is restored, the delivered count starts at cp.Offset
// and the first piece requested is the one holding the checkpoint's byte,
// which is proven whole like any other before its remainder is emitted.
// The checkpoint must lie strictly inside the file and its state must be a
// SHA-256 state over exactly cp.Offset bytes; anything else is ErrInvalid
// and leaves the pass as it was.
func (r *V1PieceReader) ResumeAt(cp Checkpoint) error {
	if r == nil || r.err != nil || r.next != 0 || r.loaded || !r.file.valid() {
		return ErrInvalid
	}
	if cp.Offset <= 0 || cp.Offset >= r.file.length {
		return fmt.Errorf("%w: checkpoint offset %d outside the file", ErrInvalid, cp.Offset)
	}
	sum, err := restoreSHA256(cp)
	if err != nil {
		return err
	}
	abs := r.file.offset + cp.Offset
	r.piece = int(abs / r.file.pieceLength)
	r.resumeSkip = int(abs - int64(r.piece)*r.file.pieceLength)
	r.next, r.sum = cp.Offset, sum
	return nil
}

// restoreSHA256 unmarshals a checkpoint's state, refusing one whose byte
// count is not the checkpoint's offset.
func restoreSHA256(cp Checkpoint) (hash.Hash, error) {
	if len(cp.State) != sha256StateLen || binary.BigEndian.Uint64(cp.State[sha256StateLen-8:]) != uint64(cp.Offset) {
		return nil, fmt.Errorf("%w: checkpoint state does not cover %d bytes", ErrInvalid, cp.Offset)
	}
	sum := sha256.New()
	if err := sum.(encoding.BinaryUnmarshaler).UnmarshalBinary(cp.State); err != nil {
		return nil, fmt.Errorf("%w: checkpoint state: %w", ErrInvalid, err)
	}
	return sum, nil
}

// skipResumed drops, from the piece just loaded, the bytes before the
// checkpoint (only for the first piece of a resumed pass).
func (r *V1PieceReader) skipResumed(start int64) {
	if r.resumeSkip == 0 {
		return
	}
	r.emitPos = r.resumeSkip - int(start)
	r.resumeSkip = 0
}
