package downloads

import (
	"context"
	"testing"

	"github.com/anacrolix/torrent/metainfo"

	"github.com/lgldsilva/jackui/internal/streamer"
)

// A watch-folder _seed row keeps seeding once completed, like a
// seed-tracker torrent, until the user stops or archives it.
func TestSeedAfterRowAutoSeedsAndPins(t *testing.T) {
	never := func(metainfo.Hash) bool { return false }
	d := Download{Status: StatusCompleted, InfoHash: seedHash, SeedAfter: true}
	if !shouldAutoSeed(d, never) {
		t.Fatal("a seed_after row must auto-seed whatever its tracker")
	}
	stopped := mustTime(t, "2026-08-14T00:00:00Z")
	d.SeedStoppedAt = &stopped
	if shouldAutoSeed(d, never) {
		t.Fatal("a stopped seed_after row must not auto-seed")
	}
	st := streamer.NewForTesting()
	w := NewWorker(WorkerConfig{Store: newTestStore(t), Streamer: st, DataDir: t.TempDir()})
	var h metainfo.Hash
	_ = h.FromHexString(seedHash)
	d.SeedStoppedAt = nil
	if !w.pinKeptSeed(d, h) || !st.IsSeedPinned(h) {
		t.Fatal("a seed_after row must be pinned")
	}
}

// Completion does not drop a seed_after torrent: it pins and reseeds it.
func TestReseedAfterCompletionKeepsSeedAfterRows(t *testing.T) {
	st := streamer.NewForTesting()
	w := NewWorker(WorkerConfig{Store: newTestStore(t), Streamer: st, DataDir: t.TempDir()})
	var drops []metainfo.Hash
	w.drop = func(h metainfo.Hash) { drops = append(drops, h) }
	w.reseedAfterCompletion(Download{UserID: 1, ID: 7, InfoHash: seedHash, Name: "x", SeedAfter: true}, false)
	var h metainfo.Hash
	_ = h.FromHexString(seedHash)
	if len(drops) != 0 || !st.IsSeedPinned(h) {
		t.Fatalf("drops=%d pinned=%v", len(drops), st.IsSeedPinned(h))
	}
}

func TestEnqueueWatchedStoresSeedAfter(t *testing.T) {
	s := newTestStore(t)
	row, ins, err := s.EnqueueWatched(context.Background(), Download{UserID: 1, InfoHash: seedHash, Magnet: "magnet:?xt=urn:btih:" + seedHash, Name: "x"},
		WatchOptions{Paused: true, SeedAfter: true}, nil)
	if err != nil || !ins || !row.SeedAfter || row.Status != StatusPaused {
		t.Fatalf("row=%+v ins=%v err=%v", row, ins, err)
	}
}
