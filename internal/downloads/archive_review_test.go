package downloads

import (
	"context"
	"errors"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/anacrolix/torrent/metainfo"

	"github.com/lgldsilva/jackui/internal/streamer"
)

// seedDropRecorder tells the plain lifecycle drop (keeps the persisted
// auto-seed) apart from DropSeed (removes it), and can refuse DropSeed.
type seedDropRecorder struct {
	mu        sync.Mutex
	drops     []metainfo.Hash
	seedDrops []metainfo.Hash
	refuse    error
}

func (r *seedDropRecorder) drop(h metainfo.Hash) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.drops = append(r.drops, h)
}

func (r *seedDropRecorder) dropSeed(h metainfo.Hash) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.seedDrops = append(r.seedDrops, h)
	return r.refuse
}

func (r *seedDropRecorder) counts() (drops, seedDrops int) {
	r.mu.Lock()
	defer r.mu.Unlock()
	return len(r.drops), len(r.seedDrops)
}

func newSeedDropWorker(t *testing.T) (*Worker, *Store, *seedDropRecorder) {
	t.Helper()
	w, store, _ := newRemoveWorker(t)
	rec := &seedDropRecorder{}
	w.drop = rec.drop
	w.dropSeed = rec.dropSeed
	return w, store, rec
}

// A row archived while its move ran must lose its persisted auto-seed too
// (DropSeed), or resumeSeeding re-seeds the archived item on the next boot.
func TestArchivedWhileMovingDropsPersistedSeed(t *testing.T) {
	w, store, rec := newSeedDropWorker(t)
	d := createArchiveRow(t, store, 1, archiveHash, 0, StatusMoving)
	archived := mustArchive(t, store, 1, d.ID, false, true)
	w.reseedAfterCompletion(*archived, false)
	if drops, seedDrops := rec.counts(); seedDrops != 1 || drops != 0 {
		t.Fatalf("drops=%d seedDrops=%d, want the persisted seed removed (DropSeed once)", drops, seedDrops)
	}
}

func (r *seedDropRecorder) setRefuse(err error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.refuse = err
}

func (w *Worker) isQuiesced(id int) bool {
	w.mu.Lock()
	defer w.mu.Unlock()
	_, ok := w.arch.quiesced[id]
	return ok
}

// A drop refused by a viewer must neither keep the torrent alive (the archived
// name only retains its data, so the idle reaper may still take it) nor end the
// matter: the archive sweep retries until the torrent is gone, then stops
// touching it while it stays gone.
func TestArchiveViewerRefusedDropIsRetried(t *testing.T) {
	w, store, rec := newSeedDropWorker(t)
	active := atomic.Bool{}
	active.Store(true)
	w.hashLoaded = func(metainfo.Hash) bool { return active.Load() }
	rec.setRefuse(streamer.ErrTorrentViewerActive)
	d := createArchiveRow(t, store, 1, archiveHash, 0, StatusDownloading)
	w.streamer.RegisterDownload(d.Name)

	w.Archive(*mustArchive(t, store, 1, d.ID, false, true))

	if w.streamer.HoldsDownload(d.Name) {
		t.Fatal("an archived row must not keep its torrent alive (idle reaper / ReleaseViewer skip held names)")
	}
	if !w.streamer.IsDownloadProtected(d.Name) {
		t.Fatal("an archived row's data must stay protected from eviction")
	}
	if w.isQuiesced(d.ID) {
		t.Fatal("a refused drop must be retried")
	}
	w.sweepArchived()
	if _, seedDrops := rec.counts(); seedDrops != 2 {
		t.Fatalf("seedDrops = %d, want the sweep to retry", seedDrops)
	}
	rec.setRefuse(nil)
	w.sweepArchived()
	active.Store(false)
	w.sweepArchived()
	if _, seedDrops := rec.counts(); seedDrops != 3 || !w.isQuiesced(d.ID) {
		t.Fatalf("seedDrops = %d quiesced=%v, want one more drop then none", seedDrops, w.isQuiesced(d.ID))
	}
}

// A paused sibling registered at boot holds the torrent name; archiving the
// completed file must still stop the torrent (the name is demoted to a
// retention) instead of being refused with ErrTorrentDownloadProtected.
func TestArchiveDemotesPausedSiblingProtection(t *testing.T) {
	w, store, rec := newSeedDropWorker(t)
	d := createArchiveRow(t, store, 1, archiveHash, 0, StatusCompleted)
	createArchiveRow(t, store, 1, archiveHash, 1, StatusPaused)
	w.streamer.RegisterDownload(d.Name)

	w.Archive(*mustArchive(t, store, 1, d.ID, false, true))

	if w.streamer.HoldsDownload(d.Name) {
		t.Fatal("the paused sibling's registration must be demoted so the drop goes through")
	}
	if !w.streamer.IsDownloadProtected(d.Name) {
		t.Fatal("the paused sibling's partial data must stay protected")
	}
	if _, seedDrops := rec.counts(); seedDrops != 1 {
		t.Fatalf("seedDrops = %d, want 1", seedDrops)
	}
}

// Archiving a row whose init is in flight cancels it; if the init still loads
// the torrent (and may persist it as a seed), the sweep drops it again. The
// init's abort (releaseProtection) must not strip the archived data's
// retention.
func TestArchiveDuringPendingInit(t *testing.T) {
	w, store, rec := newSeedDropWorker(t)
	active := atomic.Bool{}
	w.hashLoaded = func(metainfo.Hash) bool { return active.Load() }
	d := createArchiveRow(t, store, 1, archiveHash, 0, StatusDownloading)
	h := hashFromHex(t, archiveHash)
	ctx, cancel := context.WithCancel(context.Background())
	w.mu.Lock()
	w.setPendingLocked(d.ID, d.InfoHash, cancel)
	w.mu.Unlock()

	w.Archive(*mustArchive(t, store, 1, d.ID, false, true))
	if ctx.Err() == nil {
		t.Fatal("archive must cancel the in-flight init")
	}
	// The cancelled init loads the torrent anyway, then aborts its promotion.
	active.Store(true)
	w.streamer.RegisterDownload(d.Name)
	w.releaseProtection(d.Name, h, d.ID)
	if !w.streamer.IsDownloadProtected(d.Name) {
		t.Fatal("the init's abort must not drop the archived data's retention")
	}
	w.sweepArchived()
	if _, seedDrops := rec.counts(); seedDrops != 2 {
		t.Fatalf("seedDrops = %d, want the sweep to drop the late torrent", seedDrops)
	}
}

// Archived on an edge node (no worker there): the row is only flagged in the
// DB. The primary's sweep stops its still-seeding torrent and removes the
// persisted seed; the boot resume skips the hash.
func TestArchivedOnEdgeIsStoppedByPrimarySweep(t *testing.T) {
	w, store, rec := newSeedDropWorker(t)
	w.hashLoaded = func(metainfo.Hash) bool { return true }
	d := createArchiveRow(t, store, 1, archiveHash, 0, StatusCompleted)
	shared := createArchiveRow(t, store, 1, "2222222222222222222222222222222222222222", 0, StatusCompleted)
	createArchiveRow(t, store, 2, shared.InfoHash, 0, StatusCompleted)
	mustArchive(t, store, 1, d.ID, false, true)
	mustArchive(t, store, 1, shared.ID, false, true)

	w.sweepArchived()

	if _, seedDrops := rec.counts(); seedDrops != 1 {
		t.Fatalf("seedDrops = %d, want only the archived-only torrent stopped", seedDrops)
	}
	only, err := store.ArchivedOnlyHashes(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if !only[archiveHash] || only[shared.InfoHash] {
		t.Fatalf("ArchivedOnlyHashes = %v, want only %s", only, archiveHash)
	}
}

// Boot: an archived row's data is retained, not registered (registration
// would keep its torrent alive).
func TestBootRetainsArchivedRows(t *testing.T) {
	_, store, _ := newSeedDropWorker(t)
	d := createArchiveRow(t, store, 1, archiveHash, 0, StatusPaused)
	mustArchive(t, store, 1, d.ID, false, true)
	s := streamer.NewForTesting()
	registerExistingDownloads(WorkerConfig{Store: store, Streamer: s})
	if s.HoldsDownload(d.Name) || !s.IsDownloadProtected(d.Name) {
		t.Fatalf("held=%v protected=%v, want retained only", s.HoldsDownload(d.Name), s.IsDownloadProtected(d.Name))
	}
}

// Re-archived while the unarchive's re-activation ran: the seed it just
// started is stopped again.
func TestUnarchiveRacingReArchive(t *testing.T) {
	w, store, rec := newSeedDropWorker(t)
	kept, err := store.CreateSeedingFromFile(context.Background(), Download{UserID: 1, InfoHash: archiveHash, FileIndex: 0,
		FilePath: "/mnt/drive/x.mkv", FileSize: 10, Name: "x.mkv", Magnet: "magnet:?xt=urn:btih:" + archiveHash})
	if err != nil {
		t.Fatal(err)
	}
	mustArchive(t, store, 1, kept.ID, false, true)
	w.matchesSeed = func(metainfo.Hash) bool { return true }
	w.activateSeed = func(context.Context, string) error {
		mustArchive(t, store, 1, kept.ID, false, true)
		return nil
	}
	w.Unarchive(*mustArchive(t, store, 1, kept.ID, false, false))
	done := make(chan struct{})
	go func() { w.doneWG.Wait(); close(done) }()
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("unarchive goroutine did not finish")
	}
	if _, seedDrops := rec.counts(); seedDrops != 1 {
		t.Fatalf("seedDrops = %d, want the re-archived seed stopped", seedDrops)
	}
}

// linkPublication makes row the seed row of a Drive publication.
func linkPublication(t *testing.T, s *Store, id string, row int) {
	t.Helper()
	const q = `INSERT INTO publication_intents (id, idempotency_key, owner_id, source_node_id, source_path, asset_id, asset_version,
	 destination_id, target_account_id, content_size, content_digest_algorithm, content_digest, state, revision, display_name, seed_requested,
	 remote_account_id, remote_object_id, remote_version, verification_method, verification_algorithm, verification_digest, verified_at,
	 seed_download_id)
	 VALUES (?, 'key-'||?, 1, 'node-a', '/src/'||?, 'asset-'||?, 'v1', 'dest', 'acct', 5, 'sha256', ?, 'remote_verified', 1, 'x.mkv', true,
	 'acct', 'obj-'||?, 'rev', 'exact_version_full_read', 'sha256', ?, now(), ?)`
	digest := "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"
	if _, err := s.db.ExecContext(context.Background(), q, id, id, id, id, digest, id, digest, row); err != nil {
		t.Fatalf("insert intent: %v", err)
	}
}

// The keep_seeding row a Drive publication seeds through is archived and
// unarchived with its publication only: the downloads route refuses it (else
// the two disagree and the reconciler, which parks a seed once per archive,
// never stops a re-seeded row again).
func TestSetArchivedRefusesPublicationSeedRow(t *testing.T) {
	s := newTestStore(t)
	ctx := context.Background()
	kept, err := s.CreateSeedingFromFile(ctx, Download{UserID: 1, InfoHash: archiveHash, FileIndex: 0,
		FilePath: "/mnt/drive/x.mkv", FileSize: 10, Name: "x.mkv", Magnet: "magnet:?xt=urn:btih:" + archiveHash})
	if err != nil {
		t.Fatal(err)
	}
	linkPublication(t, s, "pub-1", kept.ID)
	for _, admin := range []bool{false, true} {
		row, err := s.SetArchivedScoped(ctx, 1, kept.ID, admin, true)
		if !errors.Is(err, ErrSeedsPublication) || row == nil || row.Archived() {
			t.Fatalf("admin=%v: row=%+v err=%v, want ErrSeedsPublication and no change", admin, row, err)
		}
	}
	// Archived through its publication: the downloads route cannot unarchive it.
	if _, err := s.db.ExecContext(ctx, `UPDATE downloads SET archived_at=now() WHERE id=?`, kept.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := s.SetArchivedScoped(ctx, 1, kept.ID, true, false); !errors.Is(err, ErrSeedsPublication) {
		t.Fatalf("unarchive err = %v, want ErrSeedsPublication", err)
	}
	if row, err := s.SetArchivedScoped(ctx, 1, kept.ID, false, true); !errors.Is(err, ErrSeedsPublication) || !row.Archived() {
		t.Fatalf("re-archive from the downloads route = %+v, %v; want ErrSeedsPublication, row unchanged", row, err)
	}
}
