package publicationpiecesstream

import (
	"github.com/lgldsilva/jackui/internal/publicationpieces"
)

// Checkpoint is where the pass stands (publicationpieces.Checkpoint): only
// for an open reader with no Read in progress and a healthy pass.
func (r *Reader) Checkpoint() (publicationpieces.Checkpoint, bool) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.closed || r.active > 0 || r.source.Closed() {
		return publicationpieces.Checkpoint{}, false
	}
	return r.pass.Checkpoint()
}

// ResumeAt moves a reader that has delivered nothing yet to cp
// (publicationpieces.V1PieceReader.ResumeAt): the delivered count then
// starts at cp.Offset. Refused (ErrInvalid) once closed, while a Read is in
// progress, or after any byte was delivered.
func (r *Reader) ResumeAt(cp publicationpieces.Checkpoint) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.closed || r.active > 0 || r.source.Closed() || r.snap.offset != 0 {
		return ErrInvalid
	}
	if err := r.pass.ResumeAt(cp); err != nil {
		return err
	}
	r.snap.offset = cp.Offset
	return nil
}

// Checkpoint is the body's pass checkpoint, only while the body's own
// delivered count agrees with it.
func (b *Body) Checkpoint() (publicationpieces.Checkpoint, bool) {
	cp, ok := b.r.Checkpoint()
	b.mu.Lock()
	defer b.mu.Unlock()
	if !ok || cp.Offset != b.delivered {
		return publicationpieces.Checkpoint{}, false
	}
	return cp, true
}

// ResumeAt starts a fresh body at cp: the pass resumes there and the body
// counts cp.Offset bytes as delivered, so Observed answers for the whole
// file once the rest went through Read.
func (b *Body) ResumeAt(cp publicationpieces.Checkpoint) error {
	b.mu.Lock()
	fresh := b.delivered == 0 && !b.done && b.srcErr == nil
	b.mu.Unlock()
	if !fresh {
		return ErrInvalid
	}
	if err := b.r.ResumeAt(cp); err != nil {
		return err
	}
	b.mu.Lock()
	b.delivered = cp.Offset
	b.mu.Unlock()
	return nil
}
