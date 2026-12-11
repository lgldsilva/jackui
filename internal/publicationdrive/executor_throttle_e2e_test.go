package publicationdrive

import (
	"bytes"
	"context"
	"testing"

	"github.com/lgldsilva/jackui/internal/publicationintent"
)

// A Drive throttle in the middle of the upload (the 750 GB/day cap arrives
// as 403 userRateLimitExceeded) reaches the worker through the real
// Executor as a throttle — never a terminal failure: the intent stays
// pending, and the same intent finishes once Drive accepts again.
func TestExecutorDriveThrottleIsNotTerminalAndSurfacesToTheWorker(t *testing.T) {
	content := bytes.Repeat([]byte("throttled upload resumes later, "), 64)
	e := newPiecesE2E(t, content, "intent-throttled")
	e.fake.mu.Lock()
	e.fake.refuseData, e.fake.refuseDataBody = 403, reasonBody("userRateLimitExceeded")
	e.fake.mu.Unlock()
	ctx := context.Background()
	in, err := e.executor.Execute(ctx, 7, e.created.ID, "worker-a")
	th, ok := ThrottleOf(err)
	if !ok || th.Kind != ThrottleRate || th.Reason != "userRateLimitExceeded" {
		t.Fatalf("Execute err=%v (throttle %+v %v), want the Drive throttle to surface", err, th, ok)
	}
	if in.State == publicationintent.Failed || in.State == publicationintent.RemoteVerified {
		t.Fatalf("state %s after a throttle, want it still pending", in.State)
	}
	if got, err := e.intents.Get(ctx, e.created.ID); err != nil || got.State == publicationintent.Failed {
		t.Fatalf("stored %+v err=%v, want it pending", got, err)
	}
	e.fake.mu.Lock()
	e.fake.refuseData = 0
	e.fake.mu.Unlock()
	in, err = e.executor.Execute(ctx, 7, e.created.ID, "worker-a")
	if err != nil || in.State != publicationintent.RemoteVerified {
		t.Fatalf("after the throttle: state %s err=%v, want verified", in.State, err)
	}
}
