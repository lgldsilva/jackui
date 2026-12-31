package chat

import (
	"sync"
	"time"
)

const (
	defaultPerMinute = 10
	defaultPerDay    = 200
	// The chat's catalog routes: two lookups at once and thirty a minute,
	// no daily cap (they back every question of a session).
	catalogPerMinute  = 30
	catalogConcurrent = 2
	minuteWindow      = time.Minute
	dayWindow         = 24 * time.Hour
)

type userBucket struct {
	inFlight int
	minute   []time.Time
	day      []time.Time
}

// Limiter enforces per-user in-memory limits: so many admitted requests per
// minute and per day (0: no daily quota), and so many at once.
type Limiter struct {
	mu         sync.Mutex
	now        func() time.Time
	perMinute  int
	perDay     int
	concurrent int
	users      map[int]*userBucket
}

// NewLimiter returns a Limiter with the default v1 per-user quotas of chat
// interpretation: 10/min, 200/day, and 1 concurrent request per user.
func NewLimiter() *Limiter {
	return &Limiter{
		now:        time.Now,
		perMinute:  defaultPerMinute,
		perDay:     defaultPerDay,
		concurrent: 1,
		users:      map[int]*userBucket{},
	}
}

// NewCatalogLimiter returns the budget of the catalog candidate routes.
func NewCatalogLimiter() *Limiter {
	l := NewLimiter()
	l.perMinute, l.perDay, l.concurrent = catalogPerMinute, 0, catalogConcurrent
	return l
}

// Acquire reserves one slot for uid: release (idempotent), the wait to suggest
// when refused, and whether it was admitted. It counts every admitted request
// (including cancelled ones) and only removes map entries with no active
// request and no remaining timestamps inside either window.
func (l *Limiter) Acquire(uid int) (func(), time.Duration, bool) {
	l.mu.Lock()
	defer l.mu.Unlock()

	now := l.now()
	l.pruneIdleLocked(now, uid)

	b := l.users[uid]
	if b == nil {
		b = &userBucket{}
		l.users[uid] = b
	}
	b.prune(now)

	if wait, blocked := l.blockedWait(b, now); blocked {
		if b.inFlight == 0 && b.empty() {
			delete(l.users, uid)
		}
		return nil, wait, false
	}

	b.inFlight++
	b.minute = append(b.minute, now)
	b.day = append(b.day, now)

	var once sync.Once
	release := func() {
		once.Do(func() { l.release(uid) })
	}
	return release, 0, true
}

func (l *Limiter) release(uid int) {
	l.mu.Lock()
	defer l.mu.Unlock()

	b := l.users[uid]
	if b == nil {
		return
	}
	b.inFlight--
	b.prune(l.now())
	if b.empty() {
		delete(l.users, uid)
	}
}

func (l *Limiter) blockedWait(b *userBucket, now time.Time) (time.Duration, bool) {
	if b.inFlight >= l.concurrent {
		return time.Second, true
	}
	if l.perDay > 0 && len(b.day) >= l.perDay { // the longer wait answers for both
		return clampWait(b.day[0].Add(dayWindow).Sub(now)), true
	}
	if len(b.minute) >= l.perMinute {
		return clampWait(b.minute[0].Add(minuteWindow).Sub(now)), true
	}
	return 0, false
}

func (l *Limiter) pruneIdleLocked(now time.Time, skipUID int) {
	for id, b := range l.users {
		if id == skipUID || b.inFlight > 0 {
			continue
		}
		b.prune(now)
		if b.empty() {
			delete(l.users, id)
		}
	}
}

func (b *userBucket) prune(now time.Time) {
	b.minute = keepAfter(b.minute, now.Add(-minuteWindow))
	b.day = keepAfter(b.day, now.Add(-dayWindow))
}

func (b *userBucket) empty() bool {
	return len(b.minute) == 0 && len(b.day) == 0
}

func keepAfter(ts []time.Time, cutoff time.Time) []time.Time {
	idx := 0
	for idx < len(ts) && !ts[idx].After(cutoff) {
		idx++
	}
	if idx == 0 {
		return ts
	}
	remaining := len(ts) - idx
	if remaining == 0 {
		return nil
	}
	copy(ts, ts[idx:])
	return ts[:remaining]
}

func clampWait(d time.Duration) time.Duration {
	if d < time.Second {
		return time.Second
	}
	return d
}
