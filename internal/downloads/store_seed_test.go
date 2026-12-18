package downloads

import (
	"context"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"

	"github.com/anacrolix/torrent/metainfo"

	"github.com/lgldsilva/jackui/internal/streamer"
)

const seedHash = "aabbccddeeff00112233445566778899aabbccdd"

func seedRow() Download {
	return Download{UserID: 1, InfoHash: seedHash, FileIndex: 3, FilePath: "/mnt/gdrive/jackui/movie.mkv",
		FileSize: 1234, Name: "movie.mkv", Magnet: "magnet:?xt=urn:btih:" + seedHash}
}

// CreateSeedingFromFile records an external copy as a completed, kept-seeding
// row; asking again returns the same row untouched.
func TestCreateSeedingFromFile(t *testing.T) {
	store := newTestStore(t)
	ctx := context.Background()
	d, err := store.CreateSeedingFromFile(ctx, seedRow())
	if err != nil {
		t.Fatal(err)
	}
	if d.Status != StatusCompleted || !d.KeepSeeding || d.Progress != 1 || d.BytesDownloaded != 1234 ||
		d.CompletedAt == nil || d.SeedStoppedAt != nil || d.FilePath != "/mnt/gdrive/jackui/movie.mkv" || d.FileIndex != 3 {
		t.Fatalf("row = %+v", d)
	}
	other := seedRow()
	other.FilePath = "/elsewhere/movie.mkv"
	again, err := store.CreateSeedingFromFile(ctx, other)
	if err != nil {
		t.Fatal(err)
	}
	if again.ID != d.ID || again.FilePath != d.FilePath {
		t.Fatalf("second call = %+v, want the first row untouched", again)
	}
	got, err := store.Get(ctx, 1, d.ID)
	if err != nil || !got.KeepSeeding {
		t.Fatalf("Get = %+v, %v", got, err)
	}
}

// An existing row (e.g. the user's own download of that file) is returned
// as is, never turned into a kept seed.
func TestCreateSeedingFromFileKeepsExistingRow(t *testing.T) {
	store := newTestStore(t)
	ctx := context.Background()
	r := seedRow()
	r.FilePath = ""
	existing, err := store.Create(ctx, r)
	if err != nil {
		t.Fatal(err)
	}
	got, err := store.CreateSeedingFromFile(ctx, seedRow())
	if err != nil {
		t.Fatal(err)
	}
	if got.ID != existing.ID || got.KeepSeeding || got.Status != StatusQueued {
		t.Fatalf("existing row changed: %+v", got)
	}
}

func TestCreateSeedingFromFileRefusesInvalid(t *testing.T) {
	store := newTestStore(t)
	for name, mut := range map[string]func(*Download){
		"no hash":   func(d *Download) { d.InfoHash = "" },
		"no path":   func(d *Download) { d.FilePath = "" },
		"bad index": func(d *Download) { d.FileIndex = -1 },
		"no magnet": func(d *Download) { d.Magnet = "" },
	} {
		d := seedRow()
		mut(&d)
		if _, err := store.CreateSeedingFromFile(context.Background(), d); err == nil {
			t.Fatalf("%s: accepted", name)
		}
	}
}

func TestShouldAutoSeedKeepSeedingRows(t *testing.T) {
	never := func(metainfo.Hash) bool { return false }
	d := Download{Status: StatusCompleted, InfoHash: seedHash, KeepSeeding: true}
	if shouldAutoSeed(d, never) {
		t.Fatal("a keep_seeding row must respect tracker settings")
	}
	stopped := mustTime(t, "2026-08-14T00:00:00Z")
	d.SeedStoppedAt = &stopped
	if shouldAutoSeed(d, never) {
		t.Fatal("a stopped keep_seeding row must not auto-seed")
	}
}

// A request cannot bypass the configured tracker list at boot.
func TestBootSkipsUnlistedKeepSeedingRows(t *testing.T) {
	store := newTestStore(t)
	ctx := context.Background()
	kept, err := store.CreateSeedingFromFile(ctx, seedRow())
	if err != nil {
		t.Fatal(err)
	}
	plainHash := "1111111111111111111111111111111111111111"
	plain, err := store.Create(ctx, Download{UserID: 1, InfoHash: plainHash, FileIndex: 0, FilePath: "x.mkv",
		FileSize: 1, Name: "x", Magnet: "magnet:?xt=urn:btih:" + plainHash})
	if err != nil {
		t.Fatal(err)
	}
	if err := store.SetStatus(ctx, 1, plain.ID, StatusCompleted); err != nil {
		t.Fatal(err)
	}
	st := streamer.NewForTesting()
	w := NewWorker(WorkerConfig{Store: store, Streamer: st, DataDir: t.TempDir(), DownloadDir: t.TempDir()})
	var drops []string
	w.drop = func(h metainfo.Hash) { drops = append(drops, h.HexString()) }

	w.dropCompletedNonSeedHandles()

	if len(drops) != 2 || drops[0] == drops[1] {
		t.Fatalf("drops = %v, want both unlisted torrents", drops)
	}
	var h metainfo.Hash
	_ = h.FromHexString(kept.InfoHash)
	if st.IsSeedPinned(h) {
		t.Fatal("unlisted tracker pinned at boot")
	}
}

// A keep_seeding row whose external copy is missing is never re-queued as an
// interrupted move: re-downloading it would defeat seeding from the copy.
func TestKeepSeedingRowIsNotAnOrphanCompletion(t *testing.T) {
	store := newTestStore(t)
	ctx := context.Background()
	r := seedRow()
	r.FilePath = "/nonexistent/movie.mkv"
	kept, err := store.CreateSeedingFromFile(ctx, r)
	if err != nil {
		t.Fatal(err)
	}
	dataDir := t.TempDir()
	cfg := WorkerConfig{Store: store, Streamer: streamer.NewForTesting(), DataDir: dataDir, DownloadDir: t.TempDir()}
	writeCacheFile(t, dataDir, kept.Name)
	rescueOrphanCompletion(cfg, *kept)
	got, err := store.Get(ctx, 1, kept.ID)
	if err != nil || got.Status != StatusCompleted {
		t.Fatalf("keep_seeding row re-queued: %+v %v", got, err)
	}
}

// writeCacheFile leaves a piece-cache file under dataDir/name, the evidence
// isOrphanedCompletion looks for.
func writeCacheFile(t *testing.T, dataDir, name string) {
	t.Helper()
	dir := filepath.Join(dataDir, name)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "piece"), []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
}

// The worker's lifecycle drops (tick untrack, post-completion drop) never drop
// a torrent the streamer pins as a kept seed, like a seed-tracker torrent.
func TestDropTorrentSparesPinnedSeeds(t *testing.T) {
	st := streamer.NewForTesting()
	w := &Worker{streamer: st}
	var drops []metainfo.Hash
	w.drop = func(h metainfo.Hash) { drops = append(drops, h) }
	pinned, plain := metainfo.Hash{0x1}, metainfo.Hash{0x2}
	st.PinSeed(pinned)
	w.dropTorrent(pinned)
	w.dropTorrent(plain)
	if len(drops) != 1 || drops[0] != plain {
		t.Fatalf("drops = %v, want only the unpinned hash", drops)
	}
	w.reseedAfterCompletion(Download{ID: 1, InfoHash: plain.HexString()}, false)
	if len(drops) != 2 {
		t.Fatalf("a plain completed torrent must still be dropped: %v", drops)
	}
}

// OtherCompletedRow tells the Drive seed reconciler whether ANOTHER completed
// row (any owner) still needs a torrent it is about to stop.
func TestOtherCompletedRow(t *testing.T) {
	store := newTestStore(t)
	ctx := context.Background()
	kept, err := store.CreateSeedingFromFile(ctx, seedRow())
	if err != nil {
		t.Fatal(err)
	}
	if other, err := store.OtherCompletedRow(ctx, seedHash, kept.ID); err != nil || other {
		t.Fatalf("alone: %t, %v", other, err)
	}
	mine := seedRow()
	mine.UserID, mine.FilePath = 2, ""
	created, err := store.Create(ctx, mine)
	if err != nil {
		t.Fatal(err)
	}
	if other, _ := store.OtherCompletedRow(ctx, seedHash, kept.ID); other {
		t.Fatal("a row still downloading does not need the seed")
	}
	if err := store.SetStatus(ctx, 2, created.ID, StatusCompleted); err != nil {
		t.Fatal(err)
	}
	if other, err := store.OtherCompletedRow(ctx, strings.ToUpper(seedHash), kept.ID); err != nil || !other {
		t.Fatalf("another user's completed row: %t, %v", other, err)
	}
}

// OtherCompletedRowExcept ignores every excluded row (a whole pack stopped
// together) and still sees a row outside the set.
func TestOtherCompletedRowExcept(t *testing.T) {
	store := newTestStore(t)
	ctx := context.Background()
	var ids []int64
	for i := 0; i < 3; i++ {
		row, err := store.CreateSeedingFromFile(ctx, Download{UserID: 1, InfoHash: seedHash, FileIndex: i,
			FilePath: "/mnt/drive/f" + strconv.Itoa(i), FileSize: 5, Magnet: "magnet:?xt=urn:btih:" + seedHash})
		if err != nil {
			t.Fatal(err)
		}
		ids = append(ids, int64(row.ID))
	}
	if other, err := store.OtherCompletedRowExcept(ctx, seedHash, ids); err != nil || other {
		t.Fatalf("whole set excluded = %v, %v; want false", other, err)
	}
	if other, err := store.OtherCompletedRowExcept(ctx, seedHash, ids[:2]); err != nil || !other {
		t.Fatalf("one row outside the set = %v, %v; want true", other, err)
	}
	if other, err := store.OtherCompletedRowExcept(ctx, seedHash, nil); err != nil || !other {
		t.Fatalf("nothing excluded = %v, %v; want true", other, err)
	}
}

func TestRequestLocalSeedFencesOwnershipAndState(t *testing.T) {
	s := newTestStore(t)
	ctx := context.Background()
	d, err := s.Create(ctx, seedRow())
	if err != nil {
		t.Fatal(err)
	}
	check := func(row Download, want bool) {
		t.Helper()
		ok, err := s.RequestLocalSeed(ctx, &row)
		if err != nil || ok != want {
			t.Fatalf("requested %t want %t: %v", ok, want, err)
		}
	}
	check(*d, false)
	if err = s.SetStatus(ctx, 1, d.ID, StatusCompleted); err != nil {
		t.Fatal(err)
	}
	wrong := *d
	wrong.UserID++
	check(wrong, false)
	check(*d, true)
	canceled, cancel := context.WithCancel(ctx)
	cancel()
	if ok, err := s.RequestLocalSeed(canceled, d); ok || err == nil {
		t.Fatal("ignored cancellation")
	}
}
