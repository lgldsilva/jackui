package publicationworker

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/lgldsilva/jackui/internal/nodelease"
	"github.com/lgldsilva/jackui/internal/publicationintent"
)

// A refused renewal stops the worker and cancels the Execute in flight.
func TestRunStopsWhenTheNodeLeaseIsLost(t *testing.T) {
	f := &fakes{listed: []publicationintent.Candidate{{IntentID: "slow", OwnerID: 1}}, block: map[string]bool{"slow": true}}
	f.renew = func(n int) error {
		if n == 1 {
			return nil
		}
		return nodelease.ErrLeaseLost
	}
	cfg := f.config()
	cfg.NodeTTL = 6 * time.Second // renewals every 2s; the local deadline is 6s away
	start := time.Now()
	err := runFor(t, cfg, func() bool { return false })
	if !errors.Is(err, ErrNodeLost) {
		t.Fatalf("err=%v, want ErrNodeLost", err)
	}
	if took := time.Since(start); took > 3500*time.Millisecond {
		t.Fatalf("stopped after %v: a refused renewal must stop the worker at once, not at the deadline", took)
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	if len(f.ctxErrs) != 1 || !errors.Is(f.ctxErrs[0], ErrNodeLost) {
		t.Fatalf("in-flight Execute saw %v, want its context ended by ErrNodeLost", f.ctxErrs)
	}
}

// Renewal that keeps failing transiently ends the worker at the LOCAL
// deadline (start of the last confirmed renewal + NodeTTL): not at the first
// failure, and never past a lease it cannot confirm.
func TestRunStopsWhenNoRenewalIsConfirmedBeforeTheLocalDeadline(t *testing.T) {
	f := &fakes{}
	f.renew = func(n int) error {
		if n == 1 {
			return nil
		}
		return errors.New("database unreachable")
	}
	cfg := f.config()
	cfg.NodeTTL = 1500 * time.Millisecond
	start := time.Now()
	err := runFor(t, cfg, func() bool { return false })
	took := time.Since(start)
	if !errors.Is(err, ErrNodeLost) {
		t.Fatalf("err=%v, want ErrNodeLost", err)
	}
	if took < cfg.NodeTTL-100*time.Millisecond || took > cfg.NodeTTL+time.Second {
		t.Fatalf("stopped after %v, want at the local deadline (%v)", took, cfg.NodeTTL)
	}
	if _, renews, _ := f.snapshot(); renews < 3 {
		t.Fatalf("renewals=%d, want the transient failures retried before the deadline", renews)
	}
}

// The worker confirms the lease before it does anything: a first renewal
// that fails — refused or not — ends Run with ErrNodeLost, nothing listed.
func TestRunRefusesToStartWithoutAConfirmedLease(t *testing.T) {
	for _, cause := range []error{nodelease.ErrLeaseLost, errors.New("database unreachable")} {
		f := &fakes{listed: []publicationintent.Candidate{{IntentID: "a", OwnerID: 1}}}
		f.renew = func(int) error { return cause }
		if err := Run(context.Background(), f.config()); !errors.Is(err, ErrNodeLost) {
			t.Fatalf("first renewal failing with %v: err=%v, want ErrNodeLost", cause, err)
		}
		if calls, _, lists := f.snapshot(); len(calls) != 0 || lists != 0 {
			t.Fatalf("listed %d / executed %v without a confirmed lease", lists, calls)
		}
	}
}

// Renewals name the node's own lease, and a transient failure is retried
// before the deadline instead of stopping the worker.
func TestRunRenewsEarlyAndSurvivesATransientFailure(t *testing.T) {
	f := &fakes{}
	f.renew = func(n int) error {
		if n == 2 {
			return errors.New("transient")
		}
		return nil
	}
	cfg := f.config()
	cfg.NodeTTL = 1500 * time.Millisecond
	err := runFor(t, cfg, func() bool { _, r, _ := f.snapshot(); return r >= 5 })
	if err != nil {
		t.Fatalf("err=%v, want the worker alive through one transient failure", err)
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	for _, l := range f.leases {
		if l.NodeID != lease.NodeID || l.InstanceID != lease.InstanceID || l.Epoch != lease.Epoch {
			t.Fatalf("renewed %+v, want the node's own lease", l)
		}
	}
}

// A renewal that hangs (database unreachable, no answer) is bounded by the
// local deadline: the worker stops there instead of waiting on it.
func TestAHangingRenewalStopsTheWorkerAtTheDeadline(t *testing.T) {
	f := &fakes{hangFrom: 2, listed: []publicationintent.Candidate{{IntentID: "slow", OwnerID: 1}}, block: map[string]bool{"slow": true}}
	cfg := f.config()
	cfg.NodeTTL = 1500 * time.Millisecond
	start := time.Now()
	err := runFor(t, cfg, func() bool { return false })
	if !errors.Is(err, ErrNodeLost) {
		t.Fatalf("err=%v, want ErrNodeLost", err)
	}
	if took := time.Since(start); took > cfg.NodeTTL+time.Second {
		t.Fatalf("stopped after %v, want by the local deadline (%v)", took, cfg.NodeTTL)
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	if len(f.ctxErrs) != 1 || !errors.Is(f.ctxErrs[0], ErrNodeLost) {
		t.Fatalf("in-flight Execute saw %v, want its context ended by ErrNodeLost", f.ctxErrs)
	}
}

// Successful renewals come every NodeTTL/3.
func TestRenewalsComeEveryThirdOfTheTTL(t *testing.T) {
	f := &fakes{}
	cfg := f.config()
	cfg.NodeTTL = 1500 * time.Millisecond
	if err := runFor(t, cfg, func() bool { _, r, _ := f.snapshot(); return r >= 4 }); err != nil {
		t.Fatal(err)
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	third := cfg.NodeTTL / 3
	for i := 1; i < 4; i++ {
		if gap := f.renewAt[i].Sub(f.renewAt[i-1]); gap < third-50*time.Millisecond || gap > third+300*time.Millisecond {
			t.Fatalf("renewal gap %d=%v, want about %v", i, gap, third)
		}
	}
}

// Run ending because its context was cancelled is a clean stop (nil), even
// before the first renewal; a configuration the lease store refuses is
// ErrInvalid, not a lost node.
func TestRunTellsAStopAndABadConfigurationFromALostNode(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	f := &fakes{}
	f.renew = func(int) error { return context.Canceled }
	if err := Run(ctx, f.config()); err != nil {
		t.Fatalf("Run on an ended context err=%v, want nil", err)
	}
	f = &fakes{}
	f.renew = func(int) error { return nodelease.ErrInvalid }
	if err := Run(context.Background(), f.config()); !errors.Is(err, ErrInvalid) {
		t.Fatalf("a renewal refused as invalid: err=%v, want ErrInvalid", err)
	}
}
