package streamer

import (
	"testing"
	"time"

	"github.com/anacrolix/torrent/metainfo"
)

// A pinned torrent (seeded from a Drive copy) survives the idle GC exactly
// like a seed-tracker torrent; unpinning makes it collectable again.
func TestPinSeedKeepsIdleTorrentAlive(t *testing.T) {
	s := NewForTesting()
	s.cfg.IdleTimeout = time.Hour
	tor := newTestTorrent(t)
	h := tor.InfoHash()
	s.mu.Lock()
	s.active[h] = &entry{t: tor, lastAccess: time.Now().Add(-2 * time.Hour)}
	s.mu.Unlock()

	s.PinSeed(h)
	s.PinSeed(h) // idempotent
	if dropped := s.dropIdleTorrents(time.Now()); len(dropped) != 0 {
		t.Fatalf("a pinned torrent was dropped: %v", dropped)
	}
	if !s.IsSeedPinned(h) {
		t.Fatal("IsSeedPinned = false after PinSeed")
	}
	s.UnpinSeed(h)
	s.UnpinSeed(h) // idempotent
	if s.IsSeedPinned(h) {
		t.Fatal("IsSeedPinned = true after UnpinSeed")
	}
	if dropped := s.dropIdleTorrents(time.Now()); len(dropped) != 1 || dropped[0] != h {
		t.Fatalf("an unpinned idle torrent must be dropped, got %v", dropped)
	}
}

// DropSeed is the explicit "stop seeding": it must also unpin, otherwise a
// later re-add would be kept alive forever.
func TestDropSeedUnpins(t *testing.T) {
	s := NewForTesting()
	h := metainfo.Hash{0x42}
	s.PinSeed(h)
	_ = s.DropSeed(h) // not active: the drop itself is a no-op
	if s.IsSeedPinned(h) {
		t.Fatal("DropSeed left the hash pinned")
	}
}

// A zero-value Streamer (tests, embedders) must not panic on pin calls.
func TestPinSeedOnZeroStreamer(t *testing.T) {
	s := &Streamer{}
	h := metainfo.Hash{0x01}
	s.UnpinSeed(h)
	s.PinSeed(h)
	if !s.IsSeedPinned(h) {
		t.Fatal("pin lost on a zero-value Streamer")
	}
	if s.shouldKeepSeeding(nil) {
		t.Fatal("nil torrent must never be kept")
	}
}
