package streamer

import (
	"os"
	"slices"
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

// IsRelocated reports only the ACTIVE handle that was opened on the relocated
// seed storage; a later re-add on the cache storage (another *Torrent) is not.
func TestIsRelocated(t *testing.T) {
	s := NewForTesting()
	tor := newTestTorrent(t)
	h := tor.InfoHash()
	if s.IsRelocated(h) {
		t.Fatal("inactive torrent reported relocated")
	}
	if active, _ := s.LiveFiles(h); active {
		t.Fatal("inactive torrent reported live")
	}
	s.markRelocated(h, tor, map[int]string{0: "/bulk/a"})
	if s.IsRelocated(h) {
		t.Fatal("relocated but not active must be false")
	}
	s.mu.Lock()
	s.active[h] = &entry{t: tor}
	s.mu.Unlock()
	if !s.IsRelocated(h) {
		t.Fatal("active relocated handle not reported")
	}
	if active, outside := s.LiveFiles(h); !active || len(outside) != 1 || !outside["/bulk/a"] {
		t.Fatalf("LiveFiles = %v, %v; want the relocated file", active, outside)
	}
	s.markRelocated(h, tor, nil)
	if s.IsRelocated(h) {
		t.Fatal("a handle re-added on the cache storage is not relocated")
	}
	if active, outside := s.LiveFiles(h); !active || outside != nil {
		t.Fatalf("LiveFiles = %v, %v; want an active torrent of unknown files", active, outside)
	}
}

func TestCachedFileLengths(t *testing.T) {
	dir := t.TempDir()
	h := metainfo.Hash{0x7}
	s := &Streamer{metainfoDir: dir}
	if _, ok := s.CachedFileLengths(h); ok {
		t.Fatal("no cached metainfo must report !ok")
	}
	writeCachedMetainfo(t, dir, h, nil)
	if got, ok := s.CachedFileLengths(h); !ok || len(got) != 1 {
		t.Fatalf("CachedFileLengths = %v, %t", got, ok)
	}
}

// Empty files keep their place in the list, with length 0.
func TestCachedFileLengthsOfAPackWithEmptyFiles(t *testing.T) {
	f := newEmptyFilesFixture(t)
	dir := t.TempDir()
	s := &Streamer{metainfoDir: dir}
	h := f.mi.HashInfoBytes()
	if err := s.writeCachedMetainfo(h, f.mi); err != nil {
		t.Fatal(err)
	}
	if got, ok := s.CachedFileLengths(h); !ok || !slices.Equal(got, []int64{0, 40, 0, 53}) {
		t.Fatalf("CachedFileLengths = %v, %t", got, ok)
	}
	if err := os.WriteFile(s.metainfoPath(h), []byte("d4:infoi1ee"), 0o600); err != nil {
		t.Fatal(err)
	}
	if got, ok := s.CachedFileLengths(h); ok {
		t.Fatalf("an unreadable info answered %v", got)
	}
}
