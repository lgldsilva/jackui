package downloads

import (
	"context"
	"testing"
	"time"

	"github.com/anacrolix/torrent/metainfo"
)

const archiveHash = "1111111111111111111111111111111111111111"

func createArchiveRow(t *testing.T, s *Store, user int, hash string, idx int, status string) *Download {
	t.Helper()
	ctx := context.Background()
	d, err := s.Create(ctx, Download{UserID: user, InfoHash: hash, FileIndex: idx, Name: "Show-" + hash[:4],
		FileSize: 10, Magnet: "magnet:?xt=urn:btih:" + hash})
	if err != nil {
		t.Fatal(err)
	}
	if status != StatusQueued {
		if err := s.SetStatus(ctx, user, d.ID, status); err != nil {
			t.Fatal(err)
		}
	}
	got, err := s.Get(ctx, user, d.ID)
	if err != nil {
		t.Fatal(err)
	}
	return got
}

func mustArchive(t *testing.T, s *Store, user, id int, admin, archived bool) *Download {
	t.Helper()
	d, err := s.SetArchivedScoped(context.Background(), user, id, admin, archived)
	if err != nil {
		t.Fatal(err)
	}
	return d
}

// Archiving is owner-scoped (an admin may act on any row), idempotent (the
// first archived_at is kept) and never touches the status.
func TestSetArchivedScoped(t *testing.T) {
	s := newTestStore(t)
	d := createArchiveRow(t, s, 1, archiveHash, 0, StatusPaused)
	if d.ArchivedAt != nil {
		t.Fatalf("new row archived: %+v", d.ArchivedAt)
	}
	if got := mustArchive(t, s, 2, d.ID, false, true); got != nil {
		t.Fatalf("another user archived it: %+v", got)
	}
	first := mustArchive(t, s, 1, d.ID, false, true)
	if first == nil || first.ArchivedAt == nil || first.Status != StatusPaused {
		t.Fatalf("archive = %+v", first)
	}
	again := mustArchive(t, s, 1, d.ID, false, true)
	if again.ArchivedAt == nil || !again.ArchivedAt.Equal(*first.ArchivedAt) {
		t.Fatalf("re-archive moved archived_at: %v → %v", first.ArchivedAt, again.ArchivedAt)
	}
	if got := mustArchive(t, s, 2, d.ID, false, false); got != nil {
		t.Fatalf("another user unarchived it: %+v", got)
	}
	back := mustArchive(t, s, 99, d.ID, true, false)
	if back == nil || back.ArchivedAt != nil || back.Status != StatusPaused {
		t.Fatalf("admin unarchive = %+v", back)
	}
	if got := mustArchive(t, s, 99, d.ID, true, true); got == nil || got.ArchivedAt == nil {
		t.Fatalf("admin archive = %+v", got)
	}
	if got := mustArchive(t, s, 1, 123456, false, true); got != nil {
		t.Fatalf("missing row = %+v", got)
	}
}

// The worker's and the scheduler's views skip archived rows; unarchiving
// brings them back with the status they had.
func TestArchivedRowsAreInactive(t *testing.T) {
	s := newTestStore(t)
	ctx := context.Background()
	dl := createArchiveRow(t, s, 1, archiveHash, 0, StatusDownloading)
	q := createArchiveRow(t, s, 1, archiveHash, 1, StatusQueued)
	mustArchive(t, s, 1, dl.ID, false, true)
	mustArchive(t, s, 1, q.ID, false, true)

	if active, err := s.ListActive(ctx); err != nil || len(active) != 0 {
		t.Fatalf("ListActive = %+v, %v", active, err)
	}
	if sched, err := s.ListSchedulable(ctx); err != nil || len(sched) != 0 {
		t.Fatalf("ListSchedulable = %+v, %v", sched, err)
	}
	if wanted, err := s.WantedRowsByHash(ctx, 1, archiveHash); err != nil || len(wanted) != 0 {
		t.Fatalf("WantedRowsByHash = %+v, %v", wanted, err)
	}
	if ok, err := s.PromoteToDownloading(ctx, q.ID); err != nil || ok {
		t.Fatalf("PromoteToDownloading(archived) = %v, %v", ok, err)
	}
	if all, err := s.List(ctx, 1); err != nil || len(all) != 2 {
		t.Fatalf("List must still show archived rows: %d, %v", len(all), err)
	}

	mustArchive(t, s, 1, dl.ID, false, false)
	mustArchive(t, s, 1, q.ID, false, false)
	if active, _ := s.ListActive(ctx); len(active) != 1 || active[0].ID != dl.ID {
		t.Fatalf("ListActive after unarchive = %+v", active)
	}
	if ok, err := s.PromoteToDownloading(ctx, q.ID); err != nil || !ok {
		t.Fatalf("PromoteToDownloading(unarchived) = %v, %v", ok, err)
	}
}

// OtherLiveRow / OtherCompletedRow ignore archived and stopped rows.
func TestOtherLiveRowIgnoresArchived(t *testing.T) {
	s := newTestStore(t)
	ctx := context.Background()
	mine := createArchiveRow(t, s, 1, archiveHash, 0, StatusCompleted)
	other := createArchiveRow(t, s, 2, archiveHash, 0, StatusCompleted)
	check := func(stage string, wantLive, wantCompleted bool) {
		t.Helper()
		live, err := s.OtherLiveRow(ctx, archiveHash, mine.ID)
		if err != nil || live != wantLive {
			t.Fatalf("%s: OtherLiveRow = %v, %v; want %v", stage, live, err, wantLive)
		}
		done, err := s.OtherCompletedRow(ctx, archiveHash, mine.ID)
		if err != nil || done != wantCompleted {
			t.Fatalf("%s: OtherCompletedRow = %v, %v; want %v", stage, done, err, wantCompleted)
		}
	}
	check("other seeding", true, true)
	mustArchive(t, s, 2, other.ID, false, true)
	check("other archived", false, false)
	mustArchive(t, s, 2, other.ID, false, false)
	if err := s.StopSeed(ctx, 2, other.ID); err != nil {
		t.Fatal(err)
	}
	check("other seed-stopped", false, true)
	if err := s.SetStatus(ctx, 2, other.ID, StatusDownloading); err != nil {
		t.Fatal(err)
	}
	check("other downloading", true, false)
}

func TestIsArchived(t *testing.T) {
	s := newTestStore(t)
	d := createArchiveRow(t, s, 1, archiveHash, 0, StatusMoving)
	if got, err := s.IsArchived(context.Background(), d.ID); err != nil || got {
		t.Fatalf("IsArchived = %v, %v", got, err)
	}
	mustArchive(t, s, 1, d.ID, false, true)
	if got, err := s.IsArchived(context.Background(), d.ID); err != nil || !got {
		t.Fatalf("IsArchived = %v, %v", got, err)
	}
	if _, err := s.IsArchived(context.Background(), 987654); err == nil {
		t.Fatal("missing row must error")
	}
}

// The boot seeding never re-activates (nor pins) an archived row.
func TestShouldAutoSeedSkipsArchived(t *testing.T) {
	now := time.Now()
	d := Download{Status: StatusCompleted, InfoHash: archiveHash, KeepSeeding: true}
	match := func(metainfo.Hash) bool { return true }
	if !shouldAutoSeed(d, match) {
		t.Fatal("live kept seed must auto-seed")
	}
	d.ArchivedAt = &now
	if shouldAutoSeed(d, match) {
		t.Fatal("archived row must not auto-seed")
	}
	w, _, _ := newRemoveWorker(t)
	h := hashFromHex(t, archiveHash)
	if w.pinKeptSeed(d, h) || w.streamer.IsSeedPinned(h) {
		t.Fatal("archived kept seed must not be pinned")
	}
}

// Archive tears the row's torrent down (DropSeed, no tombstone) and keeps its
// partial data protected from the cache GC.
func TestWorkerArchiveStopsTorrentKeepsFiles(t *testing.T) {
	w, store, rec := newRemoveWorker(t)
	d := createArchiveRow(t, store, 1, archiveHash, 0, StatusDownloading)
	h := hashFromHex(t, archiveHash)
	w.mu.Lock()
	w.tracked[d.ID] = &trackedDL{id: d.ID, hash: h, name: d.Name}
	w.mu.Unlock()
	w.streamer.RegisterDownload(d.Name)

	w.Archive(*mustArchive(t, store, 1, d.ID, false, true))

	if calls := rec.calls(); len(calls) != 1 || calls[0] != h {
		t.Fatalf("drops = %v, want [%s]", calls, h)
	}
	w.mu.Lock()
	_, tracked := w.tracked[d.ID]
	_, tomb := w.removed[d.ID]
	w.mu.Unlock()
	if tracked || tomb {
		t.Fatalf("tracked=%v tombstone=%v, want neither", tracked, tomb)
	}
	if !w.streamer.IsDownloadProtected(d.Name) {
		t.Fatal("archived partial data must stay protected from eviction")
	}
}

// A torrent another live row still uses is left running.
func TestWorkerArchiveSparesSharedTorrent(t *testing.T) {
	w, store, rec := newRemoveWorker(t)
	d := createArchiveRow(t, store, 1, archiveHash, 0, StatusCompleted)
	createArchiveRow(t, store, 2, archiveHash, 0, StatusCompleted)
	w.Archive(*mustArchive(t, store, 1, d.ID, false, true))
	if calls := rec.calls(); len(calls) != 0 {
		t.Fatalf("drops = %v, want none (another user seeds it)", calls)
	}
}

// A moving row is left to its move; the post-move reseed sees the archive.
func TestWorkerArchiveLeavesMovingRowToItsMove(t *testing.T) {
	w, store, rec := newRemoveWorker(t)
	d := createArchiveRow(t, store, 1, archiveHash, 0, StatusMoving)
	archived := mustArchive(t, store, 1, d.ID, false, true)
	w.Archive(*archived)
	if calls := rec.calls(); len(calls) != 0 {
		t.Fatalf("drops = %v, want none while moving", calls)
	}
	if !w.archivedMeanwhile(d.ID) {
		t.Fatal("archivedMeanwhile must see the archive")
	}
	w.reseedAfterCompletion(*archived, false)
	if calls := rec.calls(); len(calls) != 1 {
		t.Fatalf("post-move drops = %v, want the torrent stopped", calls)
	}
}

// Unarchive re-activates a completed seed (pinning a kept Drive seed) and
// leaves every other status to the tick.
func TestWorkerUnarchiveResumesSeed(t *testing.T) {
	w, store, _ := newRemoveWorker(t)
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
	mustArchive(t, store, 1, kept.ID, false, true)
	w.Unarchive(*mustArchive(t, store, 1, kept.ID, false, false))
	select {
	case m := <-activated:
		if m != "magnet:?xt=urn:btih:"+archiveHash {
			t.Fatalf("activated %q", m)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("unarchived kept seed was not re-activated")
	}
	if !w.streamer.IsSeedPinned(hashFromHex(t, archiveHash)) {
		t.Fatal("unarchived kept seed must be pinned again")
	}
	paused := createArchiveRow(t, store, 1, "2222222222222222222222222222222222222222", 0, StatusPaused)
	w.Unarchive(*paused)
	w.doneWG.Wait()
	if len(activated) != 0 {
		t.Fatal("a paused row must stay paused on unarchive")
	}
}

// Pause-All / Resume-All leave archived rows with the status they had, so an
// unarchived paused row stays paused and a queued one stays queued.
func TestBulkStatusSkipsArchived(t *testing.T) {
	s := newTestStore(t)
	ctx := context.Background()
	paused := createArchiveRow(t, s, 1, archiveHash, 0, StatusPaused)
	queued := createArchiveRow(t, s, 1, archiveHash, 1, StatusQueued)
	mustArchive(t, s, 1, paused.ID, false, true)
	mustArchive(t, s, 1, queued.ID, false, true)
	if n, err := s.RequeueForUser(ctx, 1); err != nil || n != 0 {
		t.Fatalf("RequeueForUser = %d, %v; want archived rows untouched", n, err)
	}
	if n, err := s.SetStatusForUser(ctx, 1, StatusPaused); err != nil || n != 0 {
		t.Fatalf("SetStatusForUser = %d, %v; want archived rows untouched", n, err)
	}
	for id, want := range map[int]string{paused.ID: StatusPaused, queued.ID: StatusQueued} {
		if got, _ := s.Get(ctx, 1, id); got.Status != want {
			t.Fatalf("row %d status = %s, want %s", id, got.Status, want)
		}
	}
}
