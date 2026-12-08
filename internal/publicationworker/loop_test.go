package publicationworker

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/lgldsilva/jackui/internal/publicationintent"
)

func TestRunExecutesEachClaimableIntentForItsOwner(t *testing.T) {
	f := &fakes{listed: []publicationintent.Candidate{{IntentID: "a", OwnerID: 5}, {IntentID: "b", OwnerID: 6}}}
	err := runFor(t, f.config(), func() bool { c, _, _ := f.snapshot(); return len(c) >= 2 })
	if err != nil {
		t.Fatalf("Run after its context ended err=%v, want nil", err)
	}
	calls, _, _ := f.snapshot()
	if calls[0] != (call{5, "a"}) || calls[1] != (call{6, "b"}) {
		t.Fatalf("calls=%v, want a for owner 5 then b for owner 6", calls)
	}
	for _, n := range f.nodes {
		if n != lease.NodeID {
			t.Fatalf("listed node %q, want only %q", n, lease.NodeID)
		}
	}
}

// Intents in backoff are excluded from the listing, so newer ones beyond
// the batch are reached.
func TestIntentsInBackoffDoNotHideNewerOnes(t *testing.T) {
	f := &fakes{listed: []publicationintent.Candidate{{IntentID: "bad-1", OwnerID: 1}, {IntentID: "bad-2", OwnerID: 1}, {IntentID: "new", OwnerID: 2}},
		results: map[string]error{"bad-1": errors.New("down"), "bad-2": errors.New("down")}}
	cfg := f.config()
	cfg.Batch = 2
	err := runFor(t, cfg, func() bool {
		c, _, _ := f.snapshot()
		for _, x := range c {
			if x.id == "new" {
				return true
			}
		}
		return false
	})
	if err != nil {
		t.Fatalf("err=%v", err)
	}
}

// An Execute fenced on the node stops the worker at once.
func TestRunStopsWhenExecuteIsFencedOnTheNode(t *testing.T) {
	f := &fakes{listed: []publicationintent.Candidate{{IntentID: "a", OwnerID: 1}, {IntentID: "b", OwnerID: 1}},
		results: map[string]error{"a": publicationintent.ErrNodeLeaseLost}}
	err := runFor(t, f.config(), func() bool { return false })
	if !errors.Is(err, ErrNodeLost) {
		t.Fatalf("err=%v, want ErrNodeLost", err)
	}
	if calls, _, _ := f.snapshot(); len(calls) != 1 {
		t.Fatalf("calls=%v, want nothing after the fenced one", calls)
	}
}

// An intent another worker holds is skipped without backoff; losing one
// intent's own lease is not losing the node.
func TestRunSkipsAnIntentAnotherWorkerHolds(t *testing.T) {
	f := &fakes{listed: []publicationintent.Candidate{{IntentID: "held", OwnerID: 1}, {IntentID: "lost", OwnerID: 1}, {IntentID: "b", OwnerID: 2}},
		results: map[string]error{"held": publicationintent.ErrLeaseUnavailable, "lost": publicationintent.ErrLeaseLost}}
	err := runFor(t, f.config(), func() bool {
		c, _, _ := f.snapshot()
		n := 0
		for _, x := range c {
			if x.id == "held" {
				n++
			}
		}
		return n >= 2
	})
	if err != nil {
		t.Fatalf("err=%v", err)
	}
	calls, _, _ := f.snapshot()
	if calls[2] != (call{2, "b"}) {
		t.Fatalf("calls=%v, want b executed after the held one was skipped", calls)
	}
}

// A failing intent waits out its backoff while the others keep running.
func TestAFailingIntentBacksOffWithoutStarvingTheOthers(t *testing.T) {
	f := &fakes{listed: []publicationintent.Candidate{{IntentID: "bad", OwnerID: 1}, {IntentID: "good", OwnerID: 2}},
		results: map[string]error{"bad": errors.New("provider down")}}
	count := func(id string) int {
		c, _, _ := f.snapshot()
		n := 0
		for _, x := range c {
			if x.id == id {
				n++
			}
		}
		return n
	}
	if err := runFor(t, f.config(), func() bool { return count("good") >= 4 }); err != nil {
		t.Fatalf("err=%v", err)
	}
	if n := count("bad"); n != 1 {
		t.Fatalf("the failing intent ran %d times inside its backoff, want 1", n)
	}
}

// A listing failure is retried after Poll; it does not end the worker.
func TestRunSurvivesAListingFailure(t *testing.T) {
	f := &fakes{listErr: errors.New("query failed")}
	if err := runFor(t, f.config(), func() bool { _, _, l := f.snapshot(); return l >= 3 }); err != nil {
		t.Fatalf("err=%v", err)
	}
}

// A pass that finishes nothing waits Poll before listing again: the worker
// never spins on a queue that does not move.
func TestRunWaitsPollWhenNothingFinished(t *testing.T) {
	f := &fakes{}
	cfg := f.config()
	cfg.Poll = 100 * time.Millisecond
	start := time.Now()
	if err := runFor(t, cfg, func() bool { return time.Since(start) > 450*time.Millisecond }); err != nil {
		t.Fatal(err)
	}
	if _, _, lists := f.snapshot(); lists > 7 {
		t.Fatalf("listed %d times in ~450ms with a 100ms poll", lists)
	}
}

// An Execute that returns without error but leaves the intent unfinished is
// backed off like a failure, not counted as done.
func TestAnUnfinishedIntentBacksOff(t *testing.T) {
	f := &fakes{listed: []publicationintent.Candidate{{IntentID: "stuck", OwnerID: 1}, {IntentID: "good", OwnerID: 2}},
		states: map[string]publicationintent.State{"stuck": publicationintent.Publishing}}
	count := func(id string) int {
		c, _, _ := f.snapshot()
		n := 0
		for _, x := range c {
			if x.id == id {
				n++
			}
		}
		return n
	}
	if err := runFor(t, f.config(), func() bool { return count("good") >= 4 }); err != nil {
		t.Fatal(err)
	}
	if n := count("stuck"); n != 1 {
		t.Fatalf("the unfinished intent ran %d times inside its backoff, want 1", n)
	}
}

// An intent the Executor failed for good comes back as (Failed, error): it
// is finished — not backed off, not kept in the retry state, not excluded
// from later listings.
func TestATerminallyFailedIntentIsFinished(t *testing.T) {
	f := &fakes{listed: []publicationintent.Candidate{{IntentID: "x", OwnerID: 1}, {IntentID: "good", OwnerID: 2}},
		states:  map[string]publicationintent.State{"x": publicationintent.Failed},
		results: map[string]error{"x": publicationintent.ErrSourceMismatch},
		vanish:  map[string]bool{"x": true}}
	logs := &logSink{}
	cfg := f.config()
	cfg.Logger = logs.logger()
	if err := runFor(t, cfg, func() bool { return f.count("good") >= 3 }); err != nil {
		t.Fatal(err)
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	for _, ex := range f.exclude {
		for _, id := range ex {
			if id == "x" {
				t.Fatalf("the failed intent was kept in backoff: exclude lists %v", f.exclude)
			}
		}
	}
	if strings.Contains(logs.String(), "backing off") {
		t.Fatalf("a terminal failure was logged as a backoff:\n%s", logs.String())
	}
}

// An Executor bound to another node refuses every intent (ErrNodeMismatch):
// a configuration error that stops the worker, not a reason to back off.
func TestAnExecutorForAnotherNodeStopsTheWorker(t *testing.T) {
	f := &fakes{listed: []publicationintent.Candidate{{IntentID: "a", OwnerID: 1}, {IntentID: "b", OwnerID: 1}},
		results: map[string]error{"a": publicationintent.ErrNodeMismatch}}
	if err := runFor(t, f.config(), func() bool { return false }); !errors.Is(err, ErrInvalid) {
		t.Fatalf("err=%v, want ErrInvalid", err)
	}
	if n := f.count("b"); n != 0 {
		t.Fatalf("executed %d more intent(s) after the node mismatch", n)
	}
}

// A backed-off intent is retried once its backoff ends, each wait longer
// than the last (up to RetryMax).
func TestABackedOffIntentIsRetriedWithGrowingWaits(t *testing.T) {
	f := &fakes{listed: []publicationintent.Candidate{{IntentID: "bad", OwnerID: 1}},
		results: map[string]error{"bad": errors.New("provider down")}}
	cfg := f.config()
	cfg.Poll, cfg.RetryBase, cfg.RetryMax = 5*time.Millisecond, 60*time.Millisecond, time.Second
	if err := runFor(t, cfg, func() bool { return f.count("bad") >= 4 }); err != nil {
		t.Fatal(err)
	}
	f.mu.Lock()
	ts := append([]time.Time(nil), f.times["bad"]...)
	f.mu.Unlock()
	for i := 1; i < 4; i++ {
		gap := ts[i].Sub(ts[i-1])
		want := cfg.RetryBase << (i - 1)
		if gap < want {
			t.Fatalf("retry gaps %v: gap %d=%v, want ≥ %v (the wait doubles)", ts, i, gap, want)
		}
	}
}

// The retry state forgets an intent once its backoff ended more than
// RetryMax ago: it would have been listed and retried by then if it were
// still claimable.
func TestBackingOffForgetsStaleEntries(t *testing.T) {
	w := &worker{cfg: Config{RetryMax: time.Minute}, retry: map[string]retry{
		"waiting": {failures: 1, next: time.Now().Add(time.Minute)},
		"due":     {failures: 1, next: time.Now().Add(-time.Second)},
		"stale":   {failures: 3, next: time.Now().Add(-2 * time.Minute)},
	}}
	if got := w.backingOff(); len(got) != 1 || got[0] != "waiting" {
		t.Fatalf("excluded %v, want only the intent still waiting", got)
	}
	if _, ok := w.retry["stale"]; ok {
		t.Fatal("a stale entry was kept")
	}
	if r, ok := w.retry["due"]; !ok || r.failures != 1 {
		t.Fatal("a due entry must keep its failure count, so the next backoff grows")
	}
}

// An intent listed while still inside its backoff (the exclude list is
// capped) is not executed early.
func TestAPassSkipsAnIntentStillInBackoff(t *testing.T) {
	f := &fakes{ignoreExclude: true, listed: []publicationintent.Candidate{{IntentID: "waiting", OwnerID: 1}, {IntentID: "fresh", OwnerID: 2}}}
	cfg, err := withDefaults(f.config())
	if err != nil {
		t.Fatal(err)
	}
	w := &worker{cfg: cfg, ctx: context.Background(), stop: func(error) {},
		retry: map[string]retry{"waiting": {failures: 1, next: time.Now().Add(time.Hour)}}}
	w.pass()
	if f.count("waiting") != 0 || f.count("fresh") != 1 {
		t.Fatalf("calls waiting=%d fresh=%d, want the intent in backoff skipped", f.count("waiting"), f.count("fresh"))
	}
}
