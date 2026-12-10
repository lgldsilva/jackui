package publicationintent

import (
	"context"
	"errors"
)

// RESUME WITHOUT RE-READING THE ACKNOWLEDGED PREFIX (#350).
//
// A resumable provider (Drive) that resumes a session at an acknowledged
// offset used to re-read that whole prefix from the body only to hash it:
// for a swarm source that is a re-download of everything already sent. A
// ResumableBody can instead start its pass from a checkpoint — the SHA-256
// state of an earlier pass over the SAME origin at some offset at or before
// the acknowledged one — and the provider then reads only the bytes between
// the checkpoint and its offset before sending the rest.
//
// What changes for the evidence: the observed digest still covers the whole
// file, but the checkpoint's prefix was hashed by the pass that recorded it,
// not by this one. That is no weaker than before for what decides a
// publication — the digest is never trusted on its own; the intent closes
// remote_verified only after a full readback of the exact revision matches
// it (observed_verification.go) — and a checkpoint that disagreed with what
// the provider stored fails that readback instead of publishing anything.

// ResumableBody is a ProvenBody that can start its pass from a checkpoint
// instead of byte zero.
type ResumableBody interface {
	ProvenBody
	// ResumeTo moves a FRESH body (nothing read yet) to the latest checkpoint
	// it holds for its origin at or before offset and returns the number of
	// bytes it now counts as delivered: 0 when it holds none (the body is
	// still at byte zero), never more than offset. From then on Observed
	// covers the checkpoint's prefix plus what Read delivers. An error leaves
	// the body unusable for this attempt.
	ResumeTo(ctx context.Context, offset int64) (int64, error)
}

// ResumableReader is what a provider sees of a resumable upload body: the
// reader handed to Upload implements it when its body is a ResumableBody.
// ResumeTo may be called once, before the first Read, with the offset the
// provider's session already acknowledged; it returns how many of those
// bytes the provider must NOT read from the body (0 means read them all, as
// before). An error is the body's failure, like a failed Read.
type ResumableReader interface {
	ResumeTo(offset int64) (int64, error)
}

// errResumedPastOffset: a body claimed to resume past the offset it was asked for.
var errResumedPastOffset = errors.New("streaming body resumed past the acknowledged offset")

// ResumeTo implements ResumableReader over the attempt's body. It is a
// no-op (0, nil) unless the body is a ResumableBody, nothing was read yet
// and 0 < offset <= size. The ReadGuard is consulted first, like before any
// Read; a refusal, a body failure or a body that claims more than offset is
// the reader's terminal failure.
func (r *observedUploadReader) ResumeTo(offset int64) (int64, error) {
	rb, ok := r.body.(ResumableBody)
	if proceed, err := r.beginResume(ok, offset); !proceed {
		return 0, err
	}
	n, err := r.resumeBody(rb, offset)
	r.mu.Lock()
	r.active = false
	sealed := r.sealed
	if !sealed {
		if err != nil {
			r.readErr = err
		} else {
			r.remaining -= n
		}
	}
	r.mu.Unlock()
	if sealed {
		_ = r.body.Close() // see Read: a sealed reader's last call owns Close
		return 0, ErrObservedSourceUnsettled
	}
	if err != nil {
		return 0, err
	}
	return n, nil
}

// beginResume decides, under the lock, whether ResumeTo may ask the body:
// proceed=true marks the reader active (like a Read in course); otherwise err
// is the refusal (nil for a no-op). resumable says the body is a
// ResumableBody. An offset equal to the size is accepted: Drive may have
// acknowledged every byte and lost only its final answer.
func (r *observedUploadReader) beginResume(resumable bool, offset int64) (bool, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	switch {
	case r.sealed:
		return false, ErrObservedSourceUnsettled
	case r.active:
		r.overlap = true
		return false, ErrObservedSourceUnsettled
	case r.readErr != nil:
		return false, r.readErr
	case !resumable || offset <= 0 || offset > r.size || r.remaining != r.size:
		return false, nil
	}
	r.active = true
	return true, nil
}

// resumeBody runs the guard and the body's ResumeTo, sanitizing failures.
func (r *observedUploadReader) resumeBody(rb ResumableBody, offset int64) (int64, error) {
	if r.guard != nil {
		if err := r.guard.AuthorizeRead(r.ctx); err != nil {
			return 0, sanitizeSourceFailure(err)
		}
	}
	n, err := rb.ResumeTo(r.ctx, offset)
	if err != nil {
		return 0, sanitizeSourceFailure(err)
	}
	if n < 0 || n > offset {
		return 0, sanitizeSourceFailure(errResumedPastOffset)
	}
	return n, nil
}

var _ ResumableReader = (*observedUploadReader)(nil)
