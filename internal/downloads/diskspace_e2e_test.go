package downloads

import (
	"bytes"
	"context"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/anacrolix/torrent"

	"github.com/lgldsilva/jackui/internal/streamer"
	"github.com/lgldsilva/jackui/internal/torrenttest"
	"github.com/lgldsilva/jackui/internal/transfer"
)

type diskFixture struct {
	store  *Store
	worker *Worker
	disk   *torrenttest.FailingStorage
	seed   *torrenttest.Seeder
}

// newDiskFixture runs a real worker over a real loopback swarm: a two-file
// pack served by a seeder, downloaded into a storage that fails on demand.
func newDiskFixture(t *testing.T) *diskFixture {
	t.Helper()
	src, dir := t.TempDir(), t.TempDir()
	root := filepath.Join(src, "Pack")
	if err := os.MkdirAll(root, 0o755); err != nil {
		t.Fatal(err)
	}
	for _, n := range []string{"a.mkv", "b.mkv"} {
		if err := os.WriteFile(filepath.Join(root, n), bytes.Repeat([]byte(n), 100_000), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	f := &diskFixture{store: dlwNewStore(t), disk: torrenttest.NewFailingStorage(dir), seed: torrenttest.NewSeeder(t, src, root)}
	s, err := streamer.NewLoopbackForTesting(dir, f.disk)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { s.Client().Close() })
	f.seed.Feed(t, s.Client())
	f.worker = NewWorker(WorkerConfig{
		Store: f.store, Streamer: s, DataDir: dir, Interval: 20 * time.Millisecond, Tracker: transfer.New(),
	})
	return f
}

func (f *diskFixture) add(t *testing.T, fileIndex int) *Download {
	t.Helper()
	d, err := f.store.Create(context.Background(), Download{
		UserID: 1, InfoHash: f.seed.Hash.HexString(), FileIndex: fileIndex, Magnet: f.seed.Magnet, Name: "Pack",
	})
	if err != nil {
		t.Fatal(err)
	}
	return d
}

// A full disk pauses the download with the reason on the row; once space is
// back, resuming finishes it without a restart.
func TestDiskFull_PausesWithReasonAndResumeFinishes(t *testing.T) {
	f := newDiskFixture(t)
	f.disk.Fail(syscall.ENOSPC)
	d := f.add(t, FileIndexWholeTorrent)
	f.worker.Start()
	t.Cleanup(f.worker.Stop)

	waitForStatus(t, f.store, 1, d.ID, StatusPaused, 15*time.Second)
	got, _ := f.store.Get(context.Background(), 1, d.ID)
	if !strings.HasPrefix(got.Error, "disk full: ") || got.Stalls != 0 {
		t.Fatalf("error = %q stalls = %d, want a disk-full reason and no stall", got.Error, got.Stalls)
	}

	f.disk.Fail(nil)
	if err := f.store.Requeue(context.Background(), 1, d.ID); err != nil {
		t.Fatal(err)
	}
	waitForStatus(t, f.store, 1, d.ID, StatusCompleted, 15*time.Second)
	if got, _ = f.store.Get(context.Background(), 1, d.ID); got.Error != "" {
		t.Fatalf("error after a clean finish = %q", got.Error)
	}
}

// A disk still full at resume time pauses again, before any byte is requested,
// and the owner is not notified a second time.
func TestDiskFull_ResumeOnFullDiskPausesAgain(t *testing.T) {
	f := newDiskFixture(t)
	posts := captureNtfy(t, f.worker)
	f.worker.space.free = func(string) (int64, bool) { return 500_000, true }
	d := f.add(t, FileIndexWholeTorrent)
	f.worker.Start()
	t.Cleanup(f.worker.Stop)

	for range 2 {
		waitForStatus(t, f.store, 1, d.ID, StatusPaused, 15*time.Second)
		got, _ := f.store.Get(context.Background(), 1, d.ID)
		if !strings.HasPrefix(got.Error, "disk full: 488.3 KB free on ") || !strings.HasSuffix(got.Error, ", 976.6 KB needed") {
			t.Fatalf("error = %q", got.Error)
		}
		if n, err := f.store.RequeueByIDs(context.Background(), 1, []int{d.ID}); err != nil || n != 1 {
			t.Fatalf("requeue = %d, %v", n, err)
		}
		if got, _ = f.store.Get(context.Background(), 1, d.ID); got.Status != StatusPaused && got.Error != "" {
			t.Fatalf("a resumed row keeps the old reason %q", got.Error)
		}
	}
	waitForStatus(t, f.store, 1, d.ID, StatusPaused, 15*time.Second)
	time.Sleep(100 * time.Millisecond)
	if n := posts.Load(); n != 1 {
		t.Fatalf("%d notifications, want one", n)
	}
	if f.worker.streamer.Client() == nil || f.disk.Failed() != 0 {
		t.Fatal("no chunk may be requested without space")
	}
}

// Per-file rows of a pack share the handle: a failed write pauses them all, and
// a surviving handle (someone is watching) stops fetching their files.
func TestDiskFull_PausesEveryFileOfThePack(t *testing.T) {
	f := newDiskFixture(t)
	f.disk.Fail(syscall.EROFS)
	a, b := f.add(t, 0), f.add(t, 1)
	f.worker.Start()
	t.Cleanup(f.worker.Stop)
	for _, d := range []*Download{a, b} {
		waitForStatus(t, f.store, 1, d.ID, StatusPaused, 15*time.Second)
		got, _ := f.store.Get(context.Background(), 1, d.ID)
		if !strings.HasPrefix(got.Error, "write error on ") || !strings.HasSuffix(got.Error, ": read-only file system") {
			t.Fatalf("error = %q", got.Error)
		}
	}
	// The handle was just read, so the streamer refuses the drop.
	tor, ok := f.worker.streamer.Client().Torrent(f.seed.Hash)
	if ok {
		waitFor(t, "the paused files to be unwanted", func() bool {
			return tor.Files()[0].Priority() == 0 && tor.Files()[1].Priority() == 0
		})
	}
	f.disk.Fail(nil)
	if _, err := f.store.RequeueForUser(context.Background(), 1); err != nil {
		t.Fatal(err)
	}
	for _, d := range []*Download{a, b} {
		waitForStatus(t, f.store, 1, d.ID, StatusCompleted, 15*time.Second)
	}
}

// A whole-torrent row whose priority label raised every file leaves nothing
// wanted on a handle that survives the pause.
func TestDiskFull_WholeRowReleasesLabelledFiles(t *testing.T) {
	f := newDiskFixture(t)
	d := f.add(t, FileIndexWholeTorrent)
	ctx := context.Background()
	if err := f.store.SetStatus(ctx, 1, d.ID, StatusDownloading); err != nil {
		t.Fatal(err)
	}
	f.disk.Fail(syscall.EROFS)
	f.worker.streamer.SetWriteErrorHandler(nil) // the test reports it by hand
	if _, err := f.worker.streamer.EnsureActive(ctx, f.seed.Magnet); err != nil {
		t.Fatal(err)
	}
	h := f.seed.Hash
	tor, _ := f.worker.streamer.Client().Torrent(h)
	gen := f.worker.registerGroupPending(Group{Members: []Download{*d}}, func() {})
	if _, _, ok := f.worker.initTarget(withInitGen(ctx, gen), d, h, tor); !ok {
		t.Fatal("init refused")
	}
	if err := f.worker.streamer.SetPriority(h, "high"); err != nil {
		t.Fatal(err)
	}
	f.worker.onWriteFault(streamer.WriteFault{Torrent: tor, Hash: h, Name: "Pack", Dir: "/dl", Err: syscall.EROFS})
	// With the engine stopped nothing reads as wanted, whatever its priority.
	f.worker.streamer.RetryWrites(h)
	for i := range tor.Files() {
		wantPrio(t, tor.Files(), i, torrent.PiecePriorityNone, "the only row is paused")
		if st := tor.Files()[i].State(); len(st) > 0 && st[0].Priority != torrent.PiecePriorityNone {
			t.Errorf("file %d: pieces still wanted (%v)", i, st[0].Priority)
		}
	}
	// A label set while paused must not start it either.
	if err := f.worker.streamer.SetPriority(h, "high"); err != nil {
		t.Fatal(err)
	}
	wantPrio(t, tor.Files(), 0, torrent.PiecePriorityNone, "still paused")
}
