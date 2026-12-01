package jackett

import (
	"context"
	"slices"
	"sort"
	"strings"
	"sync"
	"time"

	"golang.org/x/sync/singleflight"
)

const (
	searchCacheTTL        = 60 * time.Second
	searchCacheMaxEntries = 64
)

type cachedSearch struct {
	results   []Result
	expiresAt time.Time
}

type searchCache struct {
	ttl     time.Duration
	maxSize int
	now     func() time.Time
	mu      sync.Mutex
	entries map[string]cachedSearch
	flight  singleflight.Group
}

func newSearchCache(ttl time.Duration, maxSize int) *searchCache {
	return &searchCache{
		ttl:     ttl,
		maxSize: maxSize,
		now:     time.Now,
		entries: make(map[string]cachedSearch),
	}
}

func searchCacheKey(baseURL, query, category string, indexers []string) string {
	idx := make([]string, len(indexers))
	copy(idx, indexers)
	sort.Strings(idx)
	return baseURL + "\x00" + strings.ToLower(strings.TrimSpace(query)) + "\x00" + category + "\x00" + strings.Join(idx, ",")
}

func (sc *searchCache) get(key string) ([]Result, bool) {
	sc.mu.Lock()
	defer sc.mu.Unlock()
	e, ok := sc.entries[key]
	if !ok {
		return nil, false
	}
	if sc.now().After(e.expiresAt) {
		delete(sc.entries, key)
		return nil, false
	}
	return slices.Clone(e.results), true
}

func (sc *searchCache) set(key string, results []Result) {
	sc.mu.Lock()
	defer sc.mu.Unlock()
	now := sc.now()
	if len(sc.entries) >= sc.maxSize {
		sc.evictLocked(now)
	}
	sc.entries[key] = cachedSearch{
		results:   slices.Clone(results),
		expiresAt: now.Add(sc.ttl),
	}
}

func (sc *searchCache) evictLocked(now time.Time) {
	var oldestKey string
	var oldestExp time.Time
	for k, v := range sc.entries {
		if now.After(v.expiresAt) {
			delete(sc.entries, k)
			continue
		}
		if oldestKey == "" || v.expiresAt.Before(oldestExp) {
			oldestKey = k
			oldestExp = v.expiresAt
		}
	}
	if len(sc.entries) >= sc.maxSize && oldestKey != "" {
		delete(sc.entries, oldestKey)
	}
}

func (sc *searchCache) clear() {
	sc.mu.Lock()
	defer sc.mu.Unlock()
	clear(sc.entries)
}

func (sc *searchCache) do(ctx context.Context, key string, fn func() ([]Result, error)) ([]Result, error) {
	if cached, ok := sc.get(key); ok {
		return cached, nil
	}
	ch := sc.flight.DoChan(key, func() (any, error) {
		res, err := fn()
		if err == nil {
			sc.set(key, res)
		}
		return res, err
	})
	select {
	case <-ctx.Done():
		return nil, ctx.Err()
	case r := <-ch:
		if r.Err != nil {
			return nil, r.Err
		}
		return slices.Clone(r.Val.([]Result)), nil
	}
}
