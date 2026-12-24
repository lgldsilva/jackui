package driveplayback

import (
	"sync"
	"time"

	"github.com/anacrolix/torrent/metainfo"
)

const (
	recentFor = 15 * time.Minute
	recentMax = 65536
)

type memoryKey struct {
	hash metainfo.Hash
	file int
}

type memoryEntry struct {
	copies []driveCopy
	until  time.Time
}

// memory keeps the copies a file had until a while after the last one is gone:
// what was made from them (an HLS session) is still being served.
type memory struct {
	mu      sync.Mutex
	max     int
	now     func() time.Time
	entries map[memoryKey]memoryEntry
}

func newMemory() *memory {
	return &memory{max: recentMax, now: time.Now, entries: map[memoryKey]memoryEntry{}}
}

// put reports false when there is no room: a live entry is never dropped.
func (m *memory) put(t target, copies []driveCopy) bool {
	k := memoryKey{t.hash, t.file}
	m.mu.Lock()
	defer m.mu.Unlock()
	now := m.now()
	if _, known := m.entries[k]; !known && len(m.entries) >= m.max {
		for old, e := range m.entries {
			if !now.Before(e.until) {
				delete(m.entries, old)
			}
		}
		if len(m.entries) >= m.max {
			return false
		}
	}
	m.entries[k] = memoryEntry{copies: copies, until: now.Add(recentFor)}
	return true
}

func (m *memory) get(t target) []driveCopy {
	k := memoryKey{t.hash, t.file}
	m.mu.Lock()
	defer m.mu.Unlock()
	e, ok := m.entries[k]
	if ok && !m.now().Before(e.until) {
		delete(m.entries, k)
		return nil
	}
	return e.copies
}

// renew extends an entry; it never creates one.
func (m *memory) renew(t target) {
	k := memoryKey{t.hash, t.file}
	m.mu.Lock()
	defer m.mu.Unlock()
	if e, ok := m.entries[k]; ok {
		e.until = m.now().Add(recentFor)
		m.entries[k] = e
	}
}
