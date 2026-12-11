package publicationnodes

import (
	"context"
	"errors"
	"testing"
	"time"
)

// A pause is per (node, account): listed only for the accounts asked for,
// while it lasts; cleared one by one or all of a node's at once; a reason
// that is not a plain code is never stored as is.
func TestThrottlesArePerNodeAndAccount(t *testing.T) {
	s, _ := newStore(t)
	ctx := context.Background()
	until := time.Now().Add(time.Hour).Truncate(time.Second)
	must := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	must(s.SetThrottle(ctx, "arm", "a@example.com", until, "dailyLimitExceeded"))
	must(s.SetThrottle(ctx, "home", "a@example.com", until.Add(time.Minute), "drive said: <script>"))
	must(s.SetThrottle(ctx, "arm", "b@example.com", until, "userRateLimitExceeded"))
	must(s.SetThrottle(ctx, "arm", "c@example.com", time.Now().Add(-time.Minute), "quotaExceeded"))

	got, err := s.Throttles(ctx, []string{"a@example.com", "c@example.com"})
	if err != nil || len(got) != 2 {
		t.Fatalf("Throttles = %+v err=%v", got, err)
	}
	if got[0].NodeID != "arm" || got[0].Reason != "dailyLimitExceeded" || !got[0].Until.Equal(until) || got[1].Reason != "throttled" {
		t.Fatalf("Throttles = %+v", got)
	}
	must(s.SetThrottle(ctx, "arm", "a@example.com", time.Time{}, ""))
	if got, _ := s.Throttles(ctx, []string{"a@example.com"}); len(got) != 1 || got[0].NodeID != "home" {
		t.Fatalf("after clearing one: %+v", got)
	}
	must(s.ClearThrottles(ctx, "arm"))
	if got, _ := s.Throttles(ctx, []string{"b@example.com"}); len(got) != 0 {
		t.Fatalf("after clearing the node: %+v", got)
	}
	if got, err := s.Throttles(ctx, nil); err != nil || len(got) != 0 {
		t.Fatalf("no accounts: %+v %v", got, err)
	}
	for name, err := range map[string]error{
		"bad node":   s.SetThrottle(ctx, "Bad Id", "a", until, "x"),
		"no account": s.SetThrottle(ctx, "arm", "", until, "x"),
		"nil store":  (*Store)(nil).SetThrottle(ctx, "arm", "a", until, "x"),
		"clear bad":  s.ClearThrottles(ctx, "Bad Id"),
		"too many":   func() error { _, err := s.Throttles(ctx, make([]string, MaxThrottleAccounts+1)); return err }(),
	} {
		if !errors.Is(err, ErrInvalid) {
			t.Fatalf("%s: %v", name, err)
		}
	}
	if plainReason(string(make([]byte, MaxThrottleReason+1))) {
		t.Fatal("an over-long reason is plain")
	}
}
