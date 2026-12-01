package jackett

import (
	"context"
	"slices"
	"sort"
	"strings"
	"sync"
	"time"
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
	ttl        time.Duration
	maxSize    int
	now        func() time.Time
	mu         sync.Mutex
	entries    map[string]cachedSearch
	flights    map[string]*searchFlight
	generation uint64
}

func newSearchCache(ttl time.Duration, maxSize int) *searchCache {
	return &searchCache{
		ttl:     ttl,
		maxSize: maxSize,
		now:     time.Now,
		entries: make(map[string]cachedSearch),
		flights: make(map[string]*searchFlight),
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
	sc.generation++
	clear(sc.entries)
}

type searchFlight struct {
	key        string
	generation uint64
	done       chan struct{}
	cancel     context.CancelFunc
	waiters    int
	results    []Result
	err        error
}

func (sc *searchCache) do(ctx context.Context, key string, generation uint64, fn func(context.Context) ([]Result, error)) ([]Result, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	sc.mu.Lock()
	if e, ok := sc.entries[key]; ok && !sc.now().After(e.expiresAt) {
		sc.mu.Unlock()
		return slices.Clone(e.results), nil
	}
	f := sc.flights[key]
	if f == nil {
		shared, cancel := context.WithCancel(context.Background())
		f = &searchFlight{key: key, generation: generation, done: make(chan struct{}), cancel: cancel}
		sc.flights[key] = f
		go sc.runFlight(shared, f, fn)
	}
	f.waiters++
	sc.mu.Unlock()
	select {
	case <-ctx.Done():
		sc.mu.Lock()
		f.waiters--
		if f.waiters == 0 && sc.flights[key] == f {
			delete(sc.flights, key)
			f.cancel()
		}
		sc.mu.Unlock()
		return nil, ctx.Err()
	case <-f.done:
		return slices.Clone(f.results), f.err
	}
}

// runFlight owns the upstream request and publishes its result under the cache lock.
func (sc *searchCache) runFlight(ctx context.Context, f *searchFlight, fn func(context.Context) ([]Result, error)) {
	results, err := fn(ctx)
	sc.mu.Lock()
	f.results, f.err = results, err
	if sc.flights[f.key] == f {
		delete(sc.flights, f.key)
		if err == nil && f.generation == sc.generation {
			now := sc.now()
			if len(sc.entries) >= sc.maxSize {
				sc.evictLocked(now)
			}
			sc.entries[f.key] = cachedSearch{results: slices.Clone(results), expiresAt: now.Add(sc.ttl)}
		}
	}
	close(f.done)
	sc.mu.Unlock()
	f.cancel()
}
