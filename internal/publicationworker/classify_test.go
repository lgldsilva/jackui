package publicationworker

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/lgldsilva/jackui/internal/publicationdrive"
	"github.com/lgldsilva/jackui/internal/publicationintent"
)

func newTestWorker(t *testing.T, cfg Config) *worker {
	t.Helper()
	cfg, err := withDefaults(cfg)
	if err != nil {
		t.Fatal(err)
	}
	return &worker{cfg: cfg, ctx: context.Background(), stop: func(error) {}, retry: map[string]retry{}}
}

// A definitive authorization refusal is logged as such and backs off at
// RetryMax at once (a grant rarely comes back within RetryBase); it is not
// terminal. An authorizer that could not answer is an ordinary failure,
// backed off from RetryBase.
func TestARefusedIntentIsLoggedAsARefusalAndBacksOffAtMax(t *testing.T) {
	// The Executor's shape: ErrUnauthorized with the authorizer's own error.
	refused := fmt.Errorf("%w: %w", publicationintent.ErrUnauthorized, publicationdrive.ErrNotGranted)
	outage := fmt.Errorf("%w: %w", publicationintent.ErrUnauthorized, errors.New("authorizer database down"))
	f := &fakes{results: map[string]error{"refused": refused, "outage": outage},
		states: map[string]publicationintent.State{"refused": "", "outage": ""}}
	sink := &logSink{}
	cfg := f.config()
	cfg.RetryBase, cfg.RetryMax, cfg.Logger = time.Second, time.Hour, sink.logger()
	w := newTestWorker(t, cfg)

	start := time.Now()
	if w.execute(publicationintent.Candidate{IntentID: "refused", OwnerID: 1}) || w.execute(publicationintent.Candidate{IntentID: "outage", OwnerID: 1}) {
		t.Fatal("a refused or unanswered authorization finished the intent")
	}
	if r, ok := w.retry["refused"]; !ok || r.next.Before(start.Add(cfg.RetryMax)) {
		t.Fatalf("refused intent retry=%+v (in %v), want RetryMax (%v)", r, r.next.Sub(start), cfg.RetryMax)
	}
	if r, ok := w.retry["outage"]; !ok || r.next.After(time.Now().Add(cfg.RetryBase)) {
		t.Fatalf("outage retry=%+v (in %v), want RetryBase (%v)", r, r.next.Sub(start), cfg.RetryBase)
	}
	if logs := sink.String(); strings.Count(logs, "authorization refused") != 1 || !strings.Contains(logs, "intent=refused") {
		t.Fatalf("logs=%q, want exactly the refused intent logged as an authorization refusal", logs)
	}
}

// The Drive journal refusing a stale fence or an expired intent lease is a
// lost intent lease: skipped without backoff, the node kept.
func TestADriveStaleFenceIsSkippedAsALostIntentLease(t *testing.T) {
	lost := fmt.Errorf("%w: %w", publicationdrive.ErrState, publicationintent.ErrLeaseLost)
	f := &fakes{results: map[string]error{"a": lost}, states: map[string]publicationintent.State{"a": publicationintent.Publishing}}
	stopped := false
	w := newTestWorker(t, f.config())
	w.stop = func(error) { stopped = true }
	if w.execute(publicationintent.Candidate{IntentID: "a", OwnerID: 1}) || stopped {
		t.Fatalf("stopped=%v, want the intent skipped and the worker running", stopped)
	}
	if _, ok := w.retry["a"]; ok {
		t.Fatal("a lost intent lease was backed off")
	}
}

// A renewal that failed past the local deadline because the NODE was fenced
// carries both classes; the node class wins and the worker stops.
func TestADeadlineRenewalFencedOnTheNodeStopsTheWorker(t *testing.T) {
	deadline := fmt.Errorf("publication lease: no renewal confirmed before the local deadline: %w", publicationintent.ErrLeaseLost)
	fenced := fmt.Errorf("%w (%w)", deadline, publicationintent.ErrNodeLeaseLost)
	f := &fakes{results: map[string]error{"a": fenced}, states: map[string]publicationintent.State{"a": publicationintent.Publishing}}
	var cause error
	w := newTestWorker(t, f.config())
	w.stop = func(err error) { cause = err }
	w.execute(publicationintent.Candidate{IntentID: "a", OwnerID: 1})
	if !errors.Is(cause, ErrNodeLost) {
		t.Fatalf("stop cause=%v, want ErrNodeLost", cause)
	}
}
