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
	entries   []Entry
	expiresAt time.Time
}

type dirListCache struct {
	ttl     time.Duration
	maxSize int
	now     func() time.Time
	mu      sync.Mutex
	entries map[string]cachedDirListing
}

func newDirListCache(ttl time.Duration, maxSize int) *dirListCache {
	return &dirListCache{
		ttl:     ttl,
		maxSize: maxSize,
		now:     time.Now,
		entries: make(map[string]cachedDirListing),
	}
}

func (c *dirListCache) get(abs string) ([]Entry, bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	e, ok := c.entries[abs]
	if !ok {
		return nil, false
	}
	if c.now().After(e.expiresAt) {
		delete(c.entries, abs)
		return nil, false
	}
	return slices.Clone(e.entries), true
}

func (c *dirListCache) set(abs string, entries []Entry) {
	c.mu.Lock()
	defer c.mu.Unlock()
	now := c.now()
	if len(c.entries) >= c.maxSize {
		c.evictLocked(now)
	}
	c.entries[abs] = cachedDirListing{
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
	parent := filepath.Dir(abs)
	prefix := abs + string(filepath.Separator)
	c.mu.Lock()
	defer c.mu.Unlock()
	delete(c.entries, abs)
	delete(c.entries, parent)
	for k := range c.entries {
		if strings.HasPrefix(k, prefix) {
			delete(c.entries, k)
		}
	}
}

func (c *dirListCache) clear() {
	c.mu.Lock()
	defer c.mu.Unlock()
	clear(c.entries)
}
