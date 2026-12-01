package local

import (
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"
)

const (
	listCacheTTL        = 15 * time.Second
	listCacheMaxEntries = 128
)

type cachedDirListing struct {
	abs       string
	entries   []Entry
	expiresAt time.Time
}

type dirListCache struct {
	ttl        time.Duration
	maxSize    int
	now        func() time.Time
	mu         sync.Mutex
	entries    map[string]cachedDirListing
	generation uint64
}

func newDirListCache(ttl time.Duration, maxSize int) *dirListCache {
	return &dirListCache{
		ttl:     ttl,
		maxSize: maxSize,
		now:     time.Now,
		entries: make(map[string]cachedDirListing),
	}
}

func (c *dirListCache) get(abs string) ([]Entry, bool, uint64) {
	c.mu.Lock()
	defer c.mu.Unlock()
	e, ok := c.entries[abs]
	if !ok {
		return nil, false, c.generation
	}
	if c.now().After(e.expiresAt) {
		delete(c.entries, abs)
		return nil, false, c.generation
	}
	return slices.Clone(e.entries), true, c.generation
}

func (c *dirListCache) set(key, abs string, entries []Entry, generation uint64) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if generation != c.generation {
		return
	}
	now := c.now()
	if len(c.entries) >= c.maxSize {
		c.evictLocked(now)
	}
	c.entries[key] = cachedDirListing{
		abs:       abs,
		entries:   slices.Clone(entries),
		expiresAt: now.Add(c.ttl),
	}
}

func (c *dirListCache) evictLocked(now time.Time) {
	var oldestKey string
	var oldestExp time.Time
	for k, v := range c.entries {
		if now.After(v.expiresAt) {
			delete(c.entries, k)
			continue
		}
		if oldestKey == "" || v.expiresAt.Before(oldestExp) {
			oldestKey = k
			oldestExp = v.expiresAt
		}
	}
	if len(c.entries) >= c.maxSize && oldestKey != "" {
		delete(c.entries, oldestKey)
	}
}

func (c *dirListCache) invalidatePath(abs string) {
	abs = filepath.Clean(abs)
	c.mu.Lock()
	defer c.mu.Unlock()
	c.generation++
	for k, e := range c.entries {
		if withinPath(abs, e.abs) || withinPath(e.abs, abs) {
			delete(c.entries, k)
		}
	}

}

func withinPath(parent, child string) bool {
	rel, err := filepath.Rel(parent, child)
	return err == nil && rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator))
}

func (c *dirListCache) clear() {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.generation++
	clear(c.entries)
}
