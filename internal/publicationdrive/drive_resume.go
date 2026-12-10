package publicationdrive

import (
	"errors"

	"github.com/lgldsilva/jackui/internal/publicationintent"
)

// errResumedPastOffset: the body claimed to resume beyond the offset Drive
// acknowledged; its count can no longer be trusted.
var errResumedPastOffset = errors.New("drive upload body resumed past the acknowledged offset")

// resumeTo asks a resumable body (publicationintent.ResumableReader) to
// start at its latest checkpoint at or before offset, so the acknowledged
// prefix is not re-read from the source only to be discarded. It returns
// how many of those bytes the body skipped: 0 for any other body. A failure
// is recorded like a failed Read (failure() reports it).
func (t *bodyReadTracker) resumeTo(offset int64) (int64, error) {
	r, ok := t.body.(publicationintent.ResumableReader)
	if !ok || offset <= 0 {
		return 0, nil
	}
	t.mu.Lock()
	if t.stopped {
		t.mu.Unlock()
		return 0, errSourceStopped
	}
	t.inflight++
	t.mu.Unlock()
	n, err := r.ResumeTo(offset)
	if err == nil && (n < 0 || n > offset) {
		n, err = 0, errResumedPastOffset
	}
	t.mu.Lock()
	t.inflight--
	if err != nil && t.err == nil {
		t.err = err
	}
	t.mu.Unlock()
	return n, err
}
