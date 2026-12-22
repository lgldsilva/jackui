package downloads

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/anacrolix/torrent"

	"github.com/lgldsilva/jackui/internal/streamer"
)

func setDownloading(t *testing.T, s *Store, rows ...Download) {
	t.Helper()
	for _, d := range rows {
		if err := s.SetStatus(context.Background(), d.UserID, d.ID, StatusDownloading); err != nil {
			t.Fatal(err)
		}
	}
}

func wantRow(t *testing.T, s *Store, d Download, status string) Download {
	t.Helper()
	got, err := s.Get(context.Background(), d.UserID, d.ID)
	if err != nil || got.Status != status {
		t.Fatalf("row %d (user %d) = %q %v, want %q", d.ID, d.UserID, got.Status, err, status)
	}
	return *got
}

func eio(tor *torrent.Torrent) streamer.WriteFault {
	return streamer.WriteFault{Torrent: tor, Hash: tor.InfoHash(), Name: "Pack", Err: syscall.EIO}
}

// A row rotated to an alternative source downloads a torrent whose hash is not
// the row's: the live handle decides, for a tracked row and for one in init.
func TestOnWriteFault_FollowsTheAlternativeSource(t *testing.T) {
	store := dlwNewStore(t)
	w := dlwNewWorker(t, store, t.TempDir(), "")
	tor, files, hashHex := prioPack(t)
	original := "aa" + hashHex[2:]
	tracked, initing := prioRow(t, store, 1, original, 0), prioRow(t, store, 2, original, 1)
	// The row's own hash is the failed torrent, but it downloads another one.
	elsewhere := prioRow(t, store, 3, hashHex, 0)
	setDownloading(t, store, tracked, initing, elsewhere)
	prioTrack(w, tracked, tor, files[0])
	gen := w.registerGroupPending(Group{Members: []Download{initing}}, func() {})
	w.attributePending(withInitGen(context.Background(), gen), tor.InfoHash(), initing)
	w.tracked[elsewhere.ID] = &trackedDL{id: elsewhere.ID, hash: parseHash(original), name: "Other"}

	w.onWriteFault(eio(tor))

	wantRow(t, store, tracked, StatusPaused)
	wantRow(t, store, initing, StatusPaused)
	wantRow(t, store, elsewhere, StatusDownloading)
	wantPrio(t, files, 0, torrent.PiecePriorityNone, "its row is paused")
}

// The fault of a handle that was replaced says nothing about the new one.
func TestOnWriteFault_SparesRowsOfANewerHandle(t *testing.T) {
	store := dlwNewStore(t)
	w := dlwNewWorker(t, store, t.TempDir(), "")
	old, _, hashHex := prioPack(t)
	tor, files, _ := prioPack(t)
	d := prioRow(t, store, 1, hashHex, 0)
	setDownloading(t, store, d)
	prioTrack(w, d, tor, files[0])
	w.onWriteFault(eio(old))
	wantRow(t, store, d, StatusDownloading)
}

// The same through a real client: the write outlives the handle, the worker
// starts over on a new one, and the late error must not pause it.
func TestDiskFull_LateErrorOfADroppedHandleIsIgnored(t *testing.T) {
	f := newDiskFixture(t)
	release := f.disk.Hold()
	d := f.add(t, FileIndexWholeTorrent)
	f.worker.Start()
	t.Cleanup(f.worker.Stop)
	waitFor(t, "a write in flight", func() bool { return f.disk.Held() > 0 })
	old, _ := f.worker.streamer.Client().Torrent(f.seed.Hash)
	waitFor(t, "the row to be tracked", func() bool {
		f.worker.mu.Lock()
		defer f.worker.mu.Unlock()
		return f.worker.tracked[d.ID] != nil
	})
	releaseNew := f.disk.Hold() // the new handle's writes, apart from the old one's
	old.Drop()
	waitFor(t, "a new handle", func() bool {
		f.worker.mu.Lock()
		defer f.worker.mu.Unlock()
		td := f.worker.tracked[d.ID]
		return td != nil && td.torrent != old
	})
	release(syscall.EIO)
	time.Sleep(300 * time.Millisecond)
	wantRow(t, f.store, *d, StatusDownloading)
	f.disk.Unhold()
	releaseNew(nil)
	waitForStatus(t, f.store, 1, d.ID, StatusCompleted, 15*time.Second)
}

// The handle writes into the folder of whoever opened it first. Only that
// account reads the path; the others and the shared topic do not.
func TestOnWriteFault_NamesNoOtherAccountsFolder(t *testing.T) {
	store := dlwNewStore(t)
	w := dlwNewWorker(t, store, t.TempDir(), "/dl")
	w.resolveUsername = func(id int) string { return map[int]string{1: "alice", 2: "bob"}[id] }
	posts := make(chan string, 4)
	srv := httptest.NewServer(http.HandlerFunc(func(_ http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		posts <- r.Header.Get("Title") + " " + string(b)
	}))
	t.Cleanup(srv.Close)
	w.ntfyBaseURL, w.ntfyTopic = srv.URL, "t"
	tor, files, hashHex := prioPack(t)
	alice, bob := prioRow(t, store, 1, hashHex, 0), prioRow(t, store, 2, hashHex, 1)
	setDownloading(t, store, alice, bob)
	prioTrack(w, alice, tor, files[0])
	prioTrack(w, bob, tor, files[1])
	w.space.free = func(string) (int64, bool) { return 1024, true }

	fault := eio(tor)
	fault.Dir, fault.Err = "/dl/alice", syscall.ENOSPC
	w.onWriteFault(fault)

	need := humanBytes(files[0].Length()) + " needed"
	if got := wantRow(t, store, alice, StatusPaused).Error; got != "disk full: 1.0 KB free on /dl/alice, "+need {
		t.Errorf("the owner reads %q", got)
	}
	if got := wantRow(t, store, bob, StatusPaused).Error; got != "disk full: 1.0 KB free, "+need {
		t.Errorf("the other account reads %q", got)
	}
	if got := <-posts; strings.Contains(got, "/dl") || strings.Contains(got, "alice") {
		t.Errorf("the notification names a folder: %q", got)
	}
}

// A handle another row still uses (it left `downloading` a moment ago) is
// neither dropped nor stripped of that row's file.
func TestOnWriteFault_KeepsWhatAnotherRowUses(t *testing.T) {
	store := dlwNewStore(t)
	w, rec := dlwNewWorker(t, store, t.TempDir(), ""), &dropRecorder{}
	w.drop = rec.drop
	tor, files, hashHex := prioPack(t)
	paused, moving := prioRow(t, store, 1, hashHex, 0), prioRow(t, store, 2, hashHex, 1)
	setDownloading(t, store, paused)
	prioTrack(w, paused, tor, files[0])
	prioTrack(w, moving, tor, files[1])
	w.onWriteFault(eio(tor))
	wantRow(t, store, paused, StatusPaused)
	wantPrio(t, files, 0, torrent.PiecePriorityNone, "its row is paused")
	wantPrio(t, files, 1, torrent.PiecePriorityNormal, "another row's")
	if calls := rec.calls(); len(calls) != 0 {
		t.Errorf("dropped %v under another row", calls)
	}
}

// The whole cycle on an alternative source: the init is filed under the torrent
// it loaded, a full disk pauses the rows, and resuming finishes them.
func TestDiskFull_AlternativeSourcePausesAndResumes(t *testing.T) {
	for name, indexes := range map[string][]int{"whole": {FileIndexWholeTorrent}, "group": {0, 1}} {
		t.Run(name, func(t *testing.T) {
			f, ctx := newDiskFixture(t), context.Background()
			f.disk.Fail(syscall.ENOSPC)
			var rows []Download
			for _, idx := range indexes {
				d := prioRow(t, f.store, 1, "aa"+f.seed.Hash.HexString()[2:], idx)
				if err := f.store.SetActiveMagnet(ctx, 1, d.ID, f.seed.Magnet); err != nil {
					t.Fatal(err)
				}
				rows = append(rows, d)
			}
			f.worker.space.free = func(string) (int64, bool) {
				f.worker.mu.Lock()
				defer f.worker.mu.Unlock()
				for id, h := range f.worker.pendingHash {
					if h != f.seed.Hash {
						t.Errorf("init of row %d is filed under %v", id, h)
					}
				}
				return 1 << 40, true
			}
			f.worker.Start()
			t.Cleanup(f.worker.Stop)
			for _, d := range rows {
				waitForStatus(t, f.store, 1, d.ID, StatusPaused, 15*time.Second)
			}
			f.disk.Fail(nil)
			if _, err := f.store.RequeueForUser(ctx, 1); err != nil {
				t.Fatal(err)
			}
			for _, d := range rows {
				waitForStatus(t, f.store, 1, d.ID, StatusCompleted, 15*time.Second)
			}
		})
	}
}

// offlineWorker is a worker whose client holds the prioPack torrent, no peers.
func offlineWorker(t *testing.T) (*Worker, *Store, *torrent.Torrent) {
	t.Helper()
	store, dir := dlwNewStore(t), t.TempDir()
	st, err := streamer.NewOfflineForTesting(dir)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { st.Client().Close() })
	src, _, _ := prioPack(t)
	mi := src.Metainfo()
	if _, err := st.AddMetainfo(context.Background(), &mi); err != nil {
		t.Fatal(err)
	}
	tor, _ := st.Client().Torrent(src.InfoHash())
	return NewWorker(WorkerConfig{Store: store, Streamer: st, DataDir: dir}), store, tor
}

// An init has no handle on record yet: the client tells which one is current.
func TestOnWriteFault_SparesAnInitOnANewerHandle(t *testing.T) {
	w, store, tor := offlineWorker(t)
	old, _, hashHex := prioPack(t)
	d := prioRow(t, store, 1, hashHex, 0)
	setDownloading(t, store, d)
	w.registerGroupPending(Group{Members: []Download{d}}, func() {})
	w.onWriteFault(eio(old))
	wantRow(t, store, d, StatusDownloading)
	w.onWriteFault(eio(tor))
	wantRow(t, store, d, StatusPaused)
}
