package transcode

import "sync"

// boundedCache is a map that starts over when full: enough for per-file facts
// that are cheap to find again.
type boundedCache[V any] struct {
	mu  *sync.Mutex
	max int
	m   map[string]V
}

func newBoundedCache[V any](limit int) boundedCache[V] {
	return boundedCache[V]{mu: &sync.Mutex{}, max: limit, m: make(map[string]V)}
}

func (c boundedCache[V]) get(key string) (V, bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	v, ok := c.m[key]
	return v, ok
}

func (c boundedCache[V]) put(key string, v V) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if len(c.m) >= c.max {
		clear(c.m)
	}
	c.m[key] = v
}
