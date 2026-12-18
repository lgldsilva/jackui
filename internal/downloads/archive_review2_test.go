package downloads

import (
	"context"
	"sync"
	"testing"
	"time"

	"github.com/anacrolix/torrent/metainfo"
)

// R2-1: archiving a completed file demotes its paused sibling's registration
// to a retention; the sweep's rebuild of the retained set must keep it (the
// paused row's partial data is not archived, but still needs protecting).
func TestSweepKeepsDemotedPausedSiblingProtected(t *testing.T) {
	w, store, _ := newSeedDropWorker(t)
	w.downloadDir = t.TempDir() // completed rows were moved out: no retention of their own
	a := createArchiveRow(t, store, 1, archiveHash, 0, StatusCompleted)
	b := createArchiveRow(t, store, 1, archiveHash, 1, StatusPaused)
	w.streamer.RegisterDownload(b.Name)

	w.Archive(*mustArchive(t, store, 1, a.ID, false, true))
	w.sweepArchived()

	if !w.streamer.IsDownloadProtected(b.Name) {
		t.Fatal("the paused sibling's partial data must stay protected after the sweep")
	}
	if w.streamer.HoldsDownload(b.Name) {
		t.Fatal("…without keeping the torrent alive")
	}
}

// R2-2: a row unarchived where no worker runs (edge node, or with its Drive
// publication) is resumed by the primary's sweep: a completed kept seed seeds
// again without waiting for a restart.
func TestSweepResumesRowUnarchivedElsewhere(t *testing.T) {
	w, store, _ := newSeedDropWorker(t)
	activated := make(chan string, 2)
	w.matchesSeed = func(metainfo.Hash) bool { return true }
	w.activateSeed = func(_ context.Context, magnet string) error {
		activated <- magnet
		return nil
	}
	kept, err := store.CreateSeedingFromFile(context.Background(), Download{UserID: 1, InfoHash: archiveHash, FileIndex: 0,
		FilePath: "/mnt/drive/x.mkv", FileSize: 10, Name: "x.mkv", Magnet: "magnet:?xt=urn:btih:" + archiveHash})
	if err != nil {
		t.Fatal(err)
	}
	w.Archive(*mustArchive(t, store, 1, kept.ID, false, true))
	mustArchive(t, store, 1, kept.ID, false, false) // unarchived on an edge node: no worker call

	w.sweepArchived()
	w.doneWG.Wait()

	select {
	case <-activated:
	case <-time.After(5 * time.Second):
		t.Fatal("a row unarchived elsewhere must be re-activated by the sweep")
	}
	if !w.streamer.IsSeedPinned(hashFromHex(t, archiveHash)) {
		t.Fatal("its kept seed must be pinned again")
	}
}

// liveCheckCounter counts the "another live row?" reads.
type liveCheckCounter struct {
	mu    sync.Mutex
	calls int
	live  map[string]bool
}

func (c *liveCheckCounter) check(_ context.Context, hash string, _ int) (bool, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.calls++
	return c.live[hash], nil
}

func (c *liveCheckCounter) count() int {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.calls
}

// R2-3: the sweep works per torrent, not per file: a 3-file archived pack
// costs one live-row read and one DropSeed; a torrent held by a live row is
// not re-examined on every sweep just because it is loaded.
func TestSweepQuiescesOncePerTorrent(t *testing.T) {
	w, store, rec := newSeedDropWorker(t)
	w.hashLoaded = func(metainfo.Hash) bool { return true }
	const held = "3333333333333333333333333333333333333333"
	counter := &liveCheckCounter{live: map[string]bool{held: true}}
	w.liveRowCheck = counter.check
	for idx := 0; idx < 3; idx++ {
		d := createArchiveRow(t, store, 1, archiveHash, idx, StatusCompleted)
		mustArchive(t, store, 1, d.ID, false, true)
	}
	h := createArchiveRow(t, store, 1, held, 0, StatusCompleted)
	mustArchive(t, store, 1, h.ID, false, true)

	w.sweepArchived()
	if _, seedDrops := rec.counts(); seedDrops != 1 || counter.count() != 2 {
		t.Fatalf("seedDrops=%d liveChecks=%d, want 1 drop and 1 read per torrent (2)", seedDrops, counter.count())
	}
	w.sweepArchived()
	if counter.count() != 3 {
		t.Fatalf("liveChecks=%d after a second sweep, want only the loaded unheld torrent re-checked (3)", counter.count())
	}
}

// The sweep runs off the tick goroutine, on the first tick and then every
// archiveSweepTicks, never two at once.
func TestMaybeSweepArchivedPacing(t *testing.T) {
	w, store, rec := newSeedDropWorker(t)
	w.hashLoaded = func(metainfo.Hash) bool { return true }
	d := createArchiveRow(t, store, 1, archiveHash, 0, StatusCompleted)
	mustArchive(t, store, 1, d.ID, false, true)
	for i := 0; i < archiveSweepTicks; i++ {
		w.maybeSweepArchived()
		w.doneWG.Wait()
	}
	if _, seedDrops := rec.counts(); seedDrops != 1 {
		t.Fatalf("seedDrops = %d after %d ticks, want one sweep", seedDrops, archiveSweepTicks)
	}
	w.arch.sweeping.Store(true) // a sweep still running
	w.maybeSweepArchived()
	w.doneWG.Wait()
	if _, seedDrops := rec.counts(); seedDrops != 1 {
		t.Fatalf("seedDrops = %d, want no overlapping sweep", seedDrops)
	}
}

// R3-1: when the sweep itself demotes a paused sibling (the archive was made
// where no worker runs, or before a restart), the retained set it publishes
// at the end must include that demotion.
func TestSweepKeepsSiblingItDemotedItself(t *testing.T) {
	w, store, _ := newSeedDropWorker(t)
	w.downloadDir = t.TempDir()
	a := createArchiveRow(t, store, 1, archiveHash, 0, StatusCompleted)
	b := createArchiveRow(t, store, 1, archiveHash, 1, StatusPaused)
	w.streamer.RegisterDownload(b.Name)

	mustArchive(t, store, 1, a.ID, false, true) // DB only: no worker Archive call
	w.sweepArchived()

	if !w.streamer.IsDownloadProtected(b.Name) {
		t.Fatal("the sibling the sweep demoted must stay protected")
	}
}
