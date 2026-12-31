package tmdb

import (
	"context"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"
)

const (
	titlesCacheMax = 256
	titlesCacheTTL = 10 * time.Minute
)

type titlesCacheEntry struct {
	items []Match
	at    time.Time
	seq   uint64
}

// titlesCache is an in-memory bounded cache shared across callers (no user id,
// no errors). The zero value is ready to use.
type titlesCache struct {
	mu      sync.Mutex
	entries map[string]titlesCacheEntry
	seq     uint64
	now     func() time.Time
}

func titlesCacheKey(title string, year int, kind string) string {
	// NUL separators prevent titles containing punctuation from colliding.
	return strings.ToLower(strings.TrimSpace(title)) + "\x00" + strconv.Itoa(year) + "\x00" + kind
}

func (c *titlesCache) timeNow() time.Time {
	if c.now != nil {
		return c.now()
	}
	return time.Now()
}

func (c *titlesCache) get(key string) ([]Match, bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	e, ok := c.entries[key]
	if !ok {
		return nil, false
	}
	if !c.timeNow().Before(e.at.Add(titlesCacheTTL)) {
		delete(c.entries, key)
		return nil, false
	}
	c.seq++
	e.seq = c.seq
	c.entries[key] = e
	return slices.Clone(e.items), true
}

func (c *titlesCache) set(ctx context.Context, key string, items []Match) error {
	now := c.timeNow()
	c.mu.Lock()
	defer c.mu.Unlock()
	// The caller may have gone away while waiting for the cache lock.
	if err := ctx.Err(); err != nil {
		return err
	}
	if c.entries == nil {
		c.entries = make(map[string]titlesCacheEntry, titlesCacheMax)
	}
	if _, exists := c.entries[key]; !exists && len(c.entries) >= titlesCacheMax {
		c.evictOneLocked(now)
	}
	c.seq++
	c.entries[key] = titlesCacheEntry{
		items: slices.Clone(items),
		at:    now,
		seq:   c.seq,
	}
	return nil
}

func (c *titlesCache) evictOneLocked(now time.Time) {
	for k, e := range c.entries {
		if !now.Before(e.at.Add(titlesCacheTTL)) {
			delete(c.entries, k)
		}
	}
	if len(c.entries) < titlesCacheMax {
		return
	}
	var oldestKey string
	var oldestSeq uint64
	for k, e := range c.entries {
		if oldestKey == "" || e.seq < oldestSeq {
			oldestKey, oldestSeq = k, e.seq
		}
	}
	delete(c.entries, oldestKey)
}
