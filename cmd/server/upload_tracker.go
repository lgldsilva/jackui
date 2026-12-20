package main

import (
	"context"
	"sync"
	"time"

	"github.com/gin-gonic/gin"
)

// uploadTracker counts in-flight local-file uploads so graceful shutdown can
// drain them before force-closing connections (T1.7: the short general HTTP
// drain used to cut a long upload mid-write, losing the file). It is the
// upload-side analogue of transfer.Tracker.WaitIdle for moves. A nil tracker
// is safe everywhere: shutdown proceeds without the upload drain.
type uploadTracker struct {
	mu     sync.Mutex
	active int
}

func newUploadTracker() *uploadTracker { return &uploadTracker{} }

func (t *uploadTracker) inc() {
	if t == nil {
		return
	}
	t.mu.Lock()
	t.active++
	t.mu.Unlock()
}

func (t *uploadTracker) dec() {
	if t == nil {
		return
	}
	t.mu.Lock()
	if t.active > 0 {
		t.active--
	}
	t.mu.Unlock()
}

// ActiveCount returns how many uploads are in flight.
func (t *uploadTracker) ActiveCount() int {
	if t == nil {
		return 0
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	return t.active
}

// WaitIdle blocks until no upload is in flight or ctx is done. Anything
// still uploading when ctx expires is cut by the force-close that follows.
func (t *uploadTracker) WaitIdle(ctx context.Context) bool {
	if t == nil {
		return true
	}
	tick := time.NewTicker(10 * time.Millisecond)
	defer tick.Stop()
	for {
		if t.ActiveCount() == 0 {
			return true
		}
		select {
		case <-ctx.Done():
			return t.ActiveCount() == 0
		case <-tick.C:
		}
	}
}

// trackUploads registers the wrapped handler's execution as an in-flight
// upload for the tracker's whole duration.
func trackUploads(t *uploadTracker) gin.HandlerFunc {
	return func(c *gin.Context) {
		t.inc()
		defer func() {
			c.Writer.Flush()
			t.dec()
		}()
		c.Next()
	}
}
