package streamer

import (
	"context"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/anacrolix/torrent"
	"github.com/anacrolix/torrent/bencode"
	"github.com/anacrolix/torrent/metainfo"
)

const testSeedTracker = "https://seed-tracker.example/announce/passkey"

func TestClassifyPieceRuns(t *testing.T) {
	cases := []struct {
		name string
		runs []pieceRun
		want seedDataState
	}{
		{"no runs", nil, seedDataUnknown},
		{"all known empty", []pieceRun{{known: true}, {known: true}}, seedDataNone},
		{"one complete", []pieceRun{{known: true}, {known: true, complete: true}}, seedDataSome},
		{"still checking", []pieceRun{{known: true}, {known: true, checking: true}}, seedDataUnknown},
		{"unknown completion", []pieceRun{{known: false}}, seedDataUnknown},
		{"complete beats checking", []pieceRun{{checking: true}, {known: true, complete: true}}, seedDataSome},
	}
	for _, c := range cases {
		if got := classifyPieceRuns(c.runs); got != c.want {
			t.Errorf("%s: got %d, want %d", c.name, got, c.want)
		}
	}
}

// seedTrackerTorrent adds an info-complete single-file seed-tracker torrent to
// an offline streamer; withData writes its content to disk and verifies it.
func seedTrackerTorrent(t *testing.T, withData bool) (*Streamer, *torrent.Torrent) {
	t.Helper()
	dir := t.TempDir()
	s, err := NewOfflineForTesting(dir)
	if err != nil {
		t.Fatalf("NewOfflineForTesting: %v", err)
	}
	t.Cleanup(func() { _ = s.client.Close() })
	s.SetSeedTrackers([]string{"seed-tracker.example"})
	s.SetSeeds(newSeedsForTest(t))

	const piece = 1 << 14
	data := make([]byte, piece)
	for i := range data {
		data[i] = byte(i % 251)
	}
	h := metainfo.HashBytes(data)
	info := metainfo.Info{Name: "ghost.bin", PieceLength: piece, Length: piece, Pieces: h[:]}
	infoBytes, err := bencode.Marshal(info)
	if err != nil {
		t.Fatal(err)
	}
	if withData {
		if err := os.WriteFile(filepath.Join(dir, "ghost.bin"), data, 0o600); err != nil {
			t.Fatal(err)
		}
	}
	spec, err := torrent.TorrentSpecFromMetaInfoErr(&metainfo.MetaInfo{
		InfoBytes: infoBytes, AnnounceList: [][]string{{testSeedTracker}},
	})
	if err != nil {
		t.Fatal(err)
	}
	tor, _, err := s.client.AddTorrentSpec(spec)
	if err != nil {
		t.Fatal(err)
	}
	<-tor.GotInfo()
	if withData {
		if err := tor.VerifyDataContext(context.Background()); err != nil {
			t.Fatal(err)
		}
	}
	waitSeedDataKnown(t, tor)
	return s, tor
}

func waitSeedDataKnown(t *testing.T, tor *torrent.Torrent) {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for seedData(tor) == seedDataUnknown {
		if time.Now().After(deadline) {
			t.Fatal("piece states never settled")
		}
		time.Sleep(20 * time.Millisecond)
	}
}

// Regression: opening a seed-tracker torrent only to read its file list (the
// download modal before a Drive publication run by another node) wrote it to
// the seeds table, so every boot resumed it as an active torrent — the
// duplicate card next to the Drive card on the primary.
func TestRegisterWithoutDataDoesNotPersistSeed(t *testing.T) {
	s, tor := seedTrackerTorrent(t, false)
	s.registerTorrent(tor)
	if s.seeds.Has(context.Background(), tor.InfoHash().HexString()) {
		t.Fatal("a seed-tracker torrent with no data must not be persisted as a seed")
	}
	for i := 0; i < ghostTicks; i++ {
		s.mu.Lock()
		keep := s.shouldKeepSeeding(tor)
		s.mu.Unlock()
		if !keep {
			t.Fatalf("tick %d: kept while it may still be a late disk", i)
		}
		s.tickSeeds()
	}
	s.mu.Lock()
	keep := s.shouldKeepSeeding(tor)
	s.mu.Unlock()
	if keep {
		t.Fatal("a ghost seed-tracker torrent must be left to the idle reaper")
	}
}

func TestRegisterWithDataPersistsSeed(t *testing.T) {
	s, tor := seedTrackerTorrent(t, true)
	s.registerTorrent(tor)
	if !s.seeds.Has(context.Background(), tor.InfoHash().HexString()) {
		t.Fatal("a seed-tracker torrent with data must be persisted")
	}
	s.mu.Lock()
	keep := s.shouldKeepSeeding(tor)
	s.mu.Unlock()
	if !keep {
		t.Fatal("a seed-tracker torrent with data must keep seeding")
	}
}

func TestTickSeedsForgetsDatalessSeed(t *testing.T) {
	s, tor := seedTrackerTorrent(t, false)
	hex := tor.InfoHash().HexString()
	if err := s.seeds.Add(context.Background(), hex, "magnet:?xt=urn:btih:"+hex, "ghost"); err != nil {
		t.Fatal(err)
	}
	s.registerTorrent(tor)
	for i := 0; i < ghostTicks-1; i++ {
		s.tickSeeds()
		if !s.seeds.Has(context.Background(), hex) {
			t.Fatalf("forgotten after %d tick(s): a late mount would lose a real seed", i+1)
		}
	}
	s.tickSeeds()
	if s.seeds.Has(context.Background(), hex) {
		t.Fatal("a persisted seed with no data on this node must be forgotten")
	}
}

// A seed whose files are unreachable (bulk mount late at boot) but that has a
// download row is never forgotten.
func TestTickSeedsKeepsSeedWithDownloadRow(t *testing.T) {
	s, tor := seedTrackerTorrent(t, false)
	hex := tor.InfoHash().HexString()
	if err := s.seeds.Add(context.Background(), hex, "magnet:?xt=urn:btih:"+hex, "real"); err != nil {
		t.Fatal(err)
	}
	s.SetSeedHasDownload(func(h metainfo.Hash) bool { return h == tor.InfoHash() })
	s.registerTorrent(tor)
	for i := 0; i < ghostTicks+2; i++ {
		s.tickSeeds()
	}
	if !s.seeds.Has(context.Background(), hex) {
		t.Fatal("a seed with a download row must never be forgotten")
	}
	s.mu.Lock()
	keep := s.shouldKeepSeeding(tor)
	s.mu.Unlock()
	if !keep {
		t.Fatal("and must keep seeding")
	}
}

func TestTickSeedsPersistsOnceDataArrives(t *testing.T) {
	s, tor := seedTrackerTorrent(t, true)
	hex := tor.InfoHash().HexString()
	// Registered as if it had no data yet: the tick must persist it.
	s.mu.Lock()
	s.active[tor.InfoHash()] = &entry{t: tor, lastAccess: time.Now()}
	s.mu.Unlock()
	s.tickSeeds()
	if !s.seeds.Has(context.Background(), hex) {
		t.Fatal("tick must persist a seed-tracker torrent that has data")
	}
	if err := s.seeds.Remove(context.Background(), hex); err != nil {
		t.Fatal(err)
	}
	s.tickSeeds()
	if s.seeds.Has(context.Background(), hex) {
		t.Fatal("an already persisted entry must not be upserted on every tick")
	}
}

func TestTickSeedsKeepsPinned(t *testing.T) {
	s, tor := seedTrackerTorrent(t, false)
	hex := tor.InfoHash().HexString()
	if err := s.seeds.Add(context.Background(), hex, "magnet:?xt=urn:btih:"+hex, "pinned"); err != nil {
		t.Fatal(err)
	}
	s.PinSeed(tor.InfoHash())
	s.registerTorrent(tor)
	for i := 0; i < ghostTicks+1; i++ {
		s.tickSeeds()
	}
	if !s.seeds.Has(context.Background(), hex) {
		t.Fatal("a pinned seed must never be forgotten")
	}
}
