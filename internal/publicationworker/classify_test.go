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
