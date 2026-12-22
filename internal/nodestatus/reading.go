package nodestatus

import (
	"sync"
	"time"
)

// maxWait is the longest a caller waits for a refresh. A healthy source answers
// well within it; a hung one costs this much and is then reported from memory.
const maxWait = 250 * time.Millisecond

// staleFor bounds how old an answer may get while a refresh does not finish;
// after that the value is unknown rather than wrong.
const staleFor = time.Minute

// reading is one value kept in memory and refreshed on demand, in the
// background and one refresh at a time, so a hung source parks one goroutine
// and never the callers.
type reading struct {
	load func() (int64, bool)
	ttl  time.Duration

	mu       sync.Mutex
	value    int64
	known    bool
	loadedAt time.Time
	pending  chan struct{} // closed when the refresh in flight finishes
}

func (r *reading) get() (int64, bool) {
	r.mu.Lock()
	if !r.loadedAt.IsZero() && time.Since(r.loadedAt) < r.ttl {
		defer r.mu.Unlock()
		return r.value, r.known
	}
	if r.pending == nil {
		r.pending = make(chan struct{})
		go r.refresh(r.pending)
	}
	pending := r.pending
	r.mu.Unlock()

	timer := time.NewTimer(maxWait)
	defer timer.Stop()
	select {
	case <-pending:
	case <-timer.C:
	}

	r.mu.Lock()
	defer r.mu.Unlock()
	if !r.known || time.Since(r.loadedAt) > staleFor {
		return 0, false
	}
	return r.value, true
}

func (r *reading) refresh(done chan struct{}) {
	value, known := r.load()
	r.mu.Lock()
	r.value, r.known, r.loadedAt, r.pending = value, known, time.Now(), nil
	r.mu.Unlock()
	close(done)
}
