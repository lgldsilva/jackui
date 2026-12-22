package streamer

import (
	"sync"
	"time"

	"github.com/anacrolix/torrent/metainfo"
)

// infoHashHexLen is the length of a v1 info hash in hex, the prefix of every
// piece-verify label ("<hash>" or "<hash>-<file index>").
const infoHashHexLen = 40

// SwarmState is what the streamer knows about one torrent right now, for the
// downloads display state. The zero value is a torrent that is not loaded.
type SwarmState struct {
	// FetchingMetadata: an add is still waiting for the torrent's metadata.
	FetchingMetadata bool
	// Checking: JackUI is hashing the torrent's pieces on disk (download init
	// or a forced recheck). anacrolix's own background hashing is not included:
	// reading it costs a walk over every piece.
	Checking bool
	// SoftPaused: Pause cut the torrent's peer connections.
	SoftPaused bool
	// Seeding: the client serves the pieces it holds.
	Seeding bool
	// DownIdleSince / UpIdleSince: when the rate in that direction became 0;
	// zero while bytes flow, while paused, or before the first sample.
	DownIdleSince, UpIdleSince time.Time
}

// SwarmState reports h's SwarmState. O(1), like LiveStats: no file or piece
// walk, and it does not count as "use" of the torrent.
func (s *Streamer) SwarmState(h metainfo.Hash) SwarmState {
	if s == nil {
		return SwarmState{}
	}
	st := SwarmState{Checking: s.verifying.has(h.HexString())}
	s.mu.Lock()
	e, ok := s.active[h]
	if !ok {
		// registerTorrent only runs once the metadata is known, so a waiting
		// add of a torrent that is not active is exactly a metadata fetch.
		st.FetchingMetadata = s.addWaiters[h] > 0
		s.mu.Unlock()
		return st
	}
	sampleRateLocked(e, time.Now())
	st.SoftPaused = e.paused
	st.DownIdleSince, st.UpIdleSince = e.idle.down, e.idle.up
	t := e.t
	s.mu.Unlock()
	st.Seeding = t.Seeding()
	return st
}

// idleClock remembers since when each direction of a torrent moves nothing.
// It lives on the entry, so it goes away with the torrent.
type idleClock struct {
	down, up time.Time
	held     bool // the previous sample was taken while paused
}

// observe folds one rate sample, taken over [from, now], into the clock. A
// pause is not a stall: the clock restarts at the first sample after it.
func (c *idleClock) observe(from, now time.Time, downRate, upRate int64, paused bool) {
	if paused {
		*c = idleClock{held: true}
		return
	}
	if c.held {
		from, c.held = now, false
	}
	c.down = idleSince(c.down, from, downRate)
	c.up = idleSince(c.up, from, upRate)
}

func idleSince(prev, from time.Time, bytesPerSec int64) time.Time {
	switch {
	case bytesPerSec > 0:
		return time.Time{}
	case prev.IsZero():
		return from
	default:
		return prev
	}
}

// verifyingSet counts the piece-verify passes running per torrent. The zero
// value is ready; an entry lives only as long as its pass.
type verifyingSet struct {
	mu sync.Mutex
	n  map[string]int // info hash (hex) → running passes
}

func (v *verifyingSet) add(label string, delta int) {
	if len(label) < infoHashHexLen {
		return
	}
	h := label[:infoHashHexLen]
	v.mu.Lock()
	defer v.mu.Unlock()
	if v.n == nil {
		v.n = make(map[string]int)
	}
	if v.n[h] += delta; v.n[h] <= 0 {
		delete(v.n, h)
	}
}

func (v *verifyingSet) has(hash string) bool {
	v.mu.Lock()
	defer v.mu.Unlock()
	return v.n[hash] > 0
}
