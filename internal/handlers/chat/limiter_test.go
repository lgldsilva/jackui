package chat

import (
	"testing"
	"time"
)

// The catalog routes allow two lookups at once and thirty a minute, with no
// daily cap: a chat that keeps asking about titles must not run dry at 200.
func TestCatalogLimiterAllowsTwoAtATimeAndThirtyAMinute(t *testing.T) {
	l := NewCatalogLimiter()
	cur := time.Date(2026, 12, 30, 12, 0, 0, 0, time.UTC)
	l.now = func() time.Time { return cur }

	a, _, ok := l.Acquire(1)
	if !ok {
		t.Fatal("first acquire must succeed")
	}
	b, _, ok := l.Acquire(1)
	if !ok {
		t.Fatal("second concurrent acquire must succeed")
	}
	if _, wait, ok := l.Acquire(1); ok || wait < time.Second {
		t.Fatalf("third concurrent acquire should fail with >=1s wait, got ok=%v wait=%v", ok, wait)
	}
	l.pruneIdleLocked(cur.Add(2*time.Hour), 0)
	if l.users[1] == nil {
		t.Fatal("in-flight bucket must not be evicted")
	}
	a()
	a() // idempotent
	c, _, ok := l.Acquire(1)
	if !ok {
		t.Fatal("one release must free one slot")
	}
	b()
	c()

	for i := 3; i < 30; i++ {
		r, _, ok := l.Acquire(1)
		if !ok {
			t.Fatalf("call %d of the minute failed", i+1)
		}
		r()
	}
	if _, wait, ok := l.Acquire(1); ok || wait <= 0 {
		t.Fatalf("the 31st call of the minute should fail, got ok=%v wait=%v", ok, wait)
	}

	total := 30
	for minute := 1; minute <= 7; minute++ {
		cur = cur.Add(minuteWindow)
		for i := 0; i < 30; i++ {
			r, _, ok := l.Acquire(1)
			if !ok {
				t.Fatalf("call %d overall refused: the catalog has no daily cap", total+1)
			}
			r()
			total++
		}
	}
	if total <= defaultPerDay {
		t.Fatalf("only %d calls made, the proof needs more than %d", total, defaultPerDay)
	}
}
