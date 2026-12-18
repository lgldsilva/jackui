package publicationseed

import (
	"context"
	"slices"
	"strings"
	"sync"
	"time"
)

func (f *fakeIntents) PendingTorrent(_ context.Context, hash string, scope Candidate) ([]Candidate, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.torrentCalls++
	if f.torrentErr != nil {
		return nil, f.torrentErr
	}
	var out []Candidate
	for _, c := range append(slices.Clone(f.pending), f.beyond...) {
		if c.OwnerID == scope.OwnerID && c.SeedPath == scope.SeedPath && c.AccountID == scope.AccountID && c.LogicalID == scope.LogicalID && strings.HasPrefix(c.SourcePath, "swarm/"+hash+"/") {
			out = append(out, c)
		}
	}
	return out, nil
}

type fakeLock struct {
	ok       bool
	err      error
	released int
}

func (l *fakeLock) TryLock(context.Context) (func(), bool, error) {
	if l.err != nil || !l.ok {
		return nil, false, l.err
	}
	return func() { l.released++ }, true, nil
}

// fakeClock is a settable now().
type fakeClock struct {
	mu sync.Mutex
	t  time.Time
}

func (c *fakeClock) now() time.Time { c.mu.Lock(); defer c.mu.Unlock(); return c.t }
func (c *fakeClock) add(d time.Duration) {
	c.mu.Lock()
	c.t = c.t.Add(d)
	c.mu.Unlock()
}
