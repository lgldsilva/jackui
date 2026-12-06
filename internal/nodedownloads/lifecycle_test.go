package nodedownloads

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/lgldsilva/jackui/internal/nodelease"
)

// A restarted instance (newer epoch) recovers the jobs its predecessor left
// active, with a new fencing token, and the predecessor is fenced off.
func TestTakeoverRecoversActiveJobsAndFencesTheOldInstance(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	f.enqueue(t, "node-a", 1, 1)
	old := f.acquire(t, "node-a", time.Minute)
	held, err := f.store.ClaimNext(ctx, old)
	if err != nil {
		t.Fatal(err)
	}
	next := f.takeOver(t, old)
	recovered, err := f.store.ClaimNext(ctx, next)
	if err != nil {
		t.Fatal(err)
	}
	if recovered.ID != held.ID || recovered.ClaimInstance != next.InstanceID || recovered.ClaimEpoch != next.Epoch || recovered.FencingToken != held.FencingToken+1 {
		t.Fatalf("recovered=%+v after %+v, want the same job under the new instance with token+1", recovered, held)
	}
	if _, err := f.store.SetState(ctx, old, held.ID, Completed); !errors.Is(err, ErrLeaseLost) {
		t.Fatalf("old instance SetState err=%v, want ErrLeaseLost", err)
	}
	if got := f.get(t, held.ID); got.State != Active || got.ClaimInstance != next.InstanceID {
		t.Fatalf("fenced SetState wrote: %+v", got)
	}
}

// Even before anyone re-claims the job, the old instance cannot commit once
// its node lease is gone (released, expired or taken over).
func TestSetStateIsFencedOnTheNodeLease(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	f.enqueue(t, "node-a", 1, 1)
	a := f.acquire(t, "node-a", time.Minute)
	held, err := f.store.ClaimNext(ctx, a)
	if err != nil {
		t.Fatal(err)
	}
	f.takeOver(t, a)
	if _, err := f.store.SetState(ctx, a, held.ID, Failed); !errors.Is(err, ErrLeaseLost) || !errors.Is(err, nodelease.ErrLeaseLost) {
		t.Fatalf("SetState after takeover (job not re-claimed) err=%v, want ErrLeaseLost", err)
	}
	if got := f.get(t, held.ID); got.State != Active || got.ClaimInstance != a.InstanceID {
		t.Fatalf("fenced SetState wrote: %+v", got)
	}
}

func TestSetStateTransitions(t *testing.T) {
	for _, to := range []State{Completed, Failed, Cancelled} {
		t.Run(string(to), func(t *testing.T) {
			f := newFixture(t)
			ctx := context.Background()
			f.enqueue(t, "node-a", 1, 1)
			a := f.acquire(t, "node-a", time.Minute)
			held, err := f.store.ClaimNext(ctx, a)
			if err != nil {
				t.Fatal(err)
			}
			for _, bad := range []State{Queued, Active, "bogus"} {
				if _, err := f.store.SetState(ctx, a, held.ID, bad); !errors.Is(err, ErrInvalid) {
					t.Fatalf("active→%s err=%v, want ErrInvalid", bad, err)
				}
			}
			done, err := f.store.SetState(ctx, a, held.ID, to)
			if err != nil || done.State != to {
				t.Fatalf("active→%s = %+v err=%v", to, done, err)
			}
			if _, err := f.store.SetState(ctx, a, held.ID, to); !errors.Is(err, ErrInvalid) {
				t.Fatalf("terminal→%s err=%v, want ErrInvalid", to, err)
			}
			if _, err := f.store.SetState(ctx, a, held.ID+999, to); !errors.Is(err, ErrNoJob) {
				t.Fatalf("missing job err=%v, want ErrNoJob", err)
			}
			// A terminal job frees the (node,user,torrent) slot for a new one.
			f.enqueue(t, "node-a", 1, 1)
		})
	}
}

// A job of another node is never touched through a lease of this node, even
// with a forged claim pointing at it.
func TestSetStateRefusesAnotherNodesJob(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	f.enqueue(t, "node-b", 1, 1)
	b := f.acquire(t, "node-b", time.Minute)
	held, err := f.store.ClaimNext(ctx, b)
	if err != nil {
		t.Fatal(err)
	}
	a := f.acquire(t, "node-a", time.Minute)
	if _, err := f.store.SetState(ctx, a, held.ID, Completed); !errors.Is(err, ErrNotHeld) || errors.Is(err, nodelease.ErrLeaseLost) {
		t.Fatalf("node-a SetState on node-b's job err=%v, want ErrNotHeld (not a node-lease loss)", err)
	}
	// Knowing node-b's live instance and epoch does not let node-a act for it.
	spoofed := nodelease.Lease{NodeID: "node-a", InstanceID: b.InstanceID, Epoch: b.Epoch}
	if _, err := f.store.SetState(ctx, spoofed, held.ID, Completed); !errors.Is(err, ErrNotHeld) {
		t.Fatalf("node-a lease carrying node-b's instance err=%v, want ErrNotHeld", err)
	}
	if got := f.get(t, held.ID); got.State != Active {
		t.Fatalf("foreign SetState wrote: %+v", got)
	}
}

// A queued (unclaimed) job of the caller's own node is "not held", not a lost
// node lease.
func TestSetStateOnAnUnclaimedJobIsNotHeld(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	j := f.enqueue(t, "node-a", 1, 1)
	a := f.acquire(t, "node-a", time.Minute)
	if _, err := f.store.SetState(ctx, a, j.ID, Completed); !errors.Is(err, ErrNotHeld) || errors.Is(err, nodelease.ErrLeaseLost) {
		t.Fatalf("SetState on a queued job err=%v, want ErrNotHeld", err)
	}
}
