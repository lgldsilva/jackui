package publicationworker

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/lgldsilva/jackui/internal/publicationintent"
)

var errThrottled = errors.New("drive says later")

func throttleCfg(f *fakes, long bool, retryAfter time.Duration, events *[]string) Config {
	cfg := f.config()
	cfg.Throttled = func(err error) (Throttle, bool) {
		if errors.Is(err, errThrottled) {
			return Throttle{Reason: "userRateLimitExceeded", Long: long, RetryAfter: retryAfter}, true
		}
		return Throttle{}, false
	}
	cfg.ThrottleBase, cfg.ThrottleQuotaBase, cfg.ThrottleMax = time.Minute, 15*time.Minute, time.Hour
	cfg.OnThrottle = func(account string, until time.Time, reason string) {
		if until.IsZero() {
			*events = append(*events, "resumed:"+account)
		} else {
			*events = append(*events, account+":"+reason)
		}
	}
	return cfg
}

func until(w *worker, account string, now time.Time) time.Duration {
	return w.pauses[account].until.Sub(now)
}

// A throttle pauses ONE account: its next intents are not tried (and are
// left out of the next listings) while the other accounts' intents run on;
// the throttled intent gets no backoff of its own; consecutive throttles of
// the account double its pause up to the cap, a longer Retry-After is
// honoured, and a finished intent of the account ends its streak.
func TestAThrottlePausesOnlyItsAccount(t *testing.T) {
	f := &fakes{listed: []publicationintent.Candidate{
		{IntentID: "a1", OwnerID: 1, AccountID: "full@x"}, {IntentID: "a2", OwnerID: 1, AccountID: "full@x"},
		{IntentID: "b1", OwnerID: 2, AccountID: "free@x"},
	}, results: map[string]error{"a1": errThrottled}}
	var events []string
	w := newTestWorker(t, throttleCfg(f, false, 0, &events))
	now := time.Date(2026, 12, 11, 12, 0, 0, 0, time.UTC)
	w.clock = func() time.Time { return now }

	if !w.pass() {
		t.Fatal("the other account's intent finished: the pass made progress")
	}
	calls, _, _ := f.snapshot()
	if len(calls) != 2 || calls[0].id != "a1" || calls[1].id != "b1" {
		t.Fatalf("calls %+v, want a1 (throttled) then b1, never a2", calls)
	}
	if _, backing := w.retry["a1"]; backing {
		t.Fatal("the throttled intent got a backoff of its own")
	}
	if got := until(w, "full@x", now); got != time.Minute {
		t.Fatalf("first pause %v, want 1m", got)
	}
	if got := w.pausedAccounts(); len(got) != 1 || got[0] != "full@x" {
		t.Fatalf("paused accounts %v", got)
	}
	// The next listing skips the paused account entirely.
	w.pass()
	if calls, _, _ := f.snapshot(); len(calls) != 3 || calls[2].id != "b1" {
		t.Fatalf("calls %+v, want only b1 retried", calls)
	}
	var pauses []time.Duration
	for i := 0; i < 8; i++ {
		w.throttled("full@x", Throttle{Reason: "x"})
		pauses = append(pauses, until(w, "full@x", now))
	}
	want := []time.Duration{2 * time.Minute, 4 * time.Minute, 8 * time.Minute, 16 * time.Minute, 32 * time.Minute, time.Hour, time.Hour, time.Hour}
	for i := range want {
		if pauses[i] != want[i] {
			t.Fatalf("pauses %v, want %v", pauses, want)
		}
	}
	w.throttled("full@x", Throttle{Reason: "x", RetryAfter: 3 * time.Hour})
	if got := until(w, "full@x", now); got != 3*time.Hour {
		t.Fatalf("Retry-After 3h paused %v", got)
	}
	// Drive accepts again: the account's intent finishes and its streak ends.
	f.mu.Lock()
	f.results["a1"] = nil
	f.mu.Unlock()
	now = now.Add(4 * time.Hour)
	if !w.pass() || len(w.pauses) != 0 || len(w.pausedAccounts()) != 0 {
		t.Fatalf("after recovery: pauses=%v", w.pauses)
	}
	if len(events) < 2 || events[0] != "full@x:userRateLimitExceeded" || events[len(events)-1] != "resumed:full@x" {
		t.Fatalf("events %v", events)
	}
}

// A quota starts from the longer base; an ended pause is forgotten once it
// is ThrottleMax old (the next throttle starts over).
func TestAQuotaThrottleStartsLongerAndOldStreaksAreForgotten(t *testing.T) {
	f := &fakes{listed: []publicationintent.Candidate{{IntentID: "a", OwnerID: 1, AccountID: "x"}}, results: map[string]error{"a": errThrottled}}
	var events []string
	w := newTestWorker(t, throttleCfg(f, true, 0, &events))
	now := time.Now()
	w.clock = func() time.Time { return now }
	w.pass()
	if got := until(w, "x", now); got != 15*time.Minute {
		t.Fatalf("quota pause %v, want 15m", got)
	}
	now = now.Add(15*time.Minute + time.Hour + time.Second)
	if got := w.pausedAccounts(); len(got) != 0 || len(w.pauses) != 0 {
		t.Fatalf("an old streak is kept: %v %v", got, w.pauses)
	}
}

// Without a classifier (or for any other error) nothing changes: the
// intent backs off on its own and the next one is tried.
func TestOtherErrorsKeepThePerIntentBackoff(t *testing.T) {
	f := &fakes{listed: []publicationintent.Candidate{{IntentID: "a", OwnerID: 1}, {IntentID: "b", OwnerID: 1}},
		results: map[string]error{"a": errors.New("swarm stalled")}}
	var events []string
	w := newTestWorker(t, throttleCfg(f, false, 0, &events))
	if !w.pass() {
		t.Fatal("b finished: the pass made progress")
	}
	if _, backing := w.retry["a"]; !backing || len(w.pauses) != 0 || len(events) != 0 {
		t.Fatalf("retry=%v pauses=%v events=%v", w.retry, w.pauses, events)
	}
}

func TestThrottleConfigIsValidated(t *testing.T) {
	f := &fakes{}
	for name, mutate := range map[string]func(*Config){
		"negative base": func(c *Config) { c.ThrottleBase = -1 },
		"max below base": func(c *Config) {
			c.ThrottleBase, c.ThrottleMax = time.Hour, time.Minute
		},
		"max below quota base": func(c *Config) {
			c.ThrottleQuotaBase, c.ThrottleMax = 2*time.Hour, time.Hour
		},
	} {
		cfg := f.config()
		mutate(&cfg)
		if _, err := withDefaults(cfg); !errors.Is(err, ErrInvalid) {
			t.Fatalf("%s: err=%v", name, err)
		}
	}
	cfg, err := withDefaults(f.config())
	if err != nil || cfg.ThrottleBase != time.Minute || cfg.ThrottleQuotaBase != 15*time.Minute || cfg.ThrottleMax != time.Hour {
		t.Fatalf("defaults %+v err=%v", cfg, err)
	}
}

// A worker starting afresh clears every pause its node recorded before (the
// pauses lived in the previous run's memory).
func TestAStartingWorkerClearsTheNodesPauses(t *testing.T) {
	var events []string
	w := newTestWorker(t, throttleCfg(&fakes{}, false, 0, &events))
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	w.ctx = ctx
	w.loop()
	if len(events) != 1 || events[0] != "resumed:" {
		t.Fatalf("events %v, want one clear-all", events)
	}
}
