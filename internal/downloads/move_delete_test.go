package downloads

import (
	"context"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"sync/atomic"
	"syscall"
	"testing"
	"time"

	"github.com/anacrolix/torrent"
	"github.com/anacrolix/torrent/metainfo"

	"github.com/lgldsilva/jackui/internal/metrics/events"
	"github.com/lgldsilva/jackui/internal/streamer"
	"github.com/lgldsilva/jackui/internal/transfer"
)

// moveRig drives real completion moves through the worker with every outward
// effect of a finished download observable: ntfy, metrics, torrent drops and
// the re-seed decision.
type moveRig struct {
	t               *testing.T
	w               *Worker
	store           *Store
	s               *streamer.Streamer
	rec             *dropRecorder
	dataDir, dstDir string
	tor             *torrent.Torrent
	ntfy, reseeds   atomic.Int32
	done, failed    float64
}

// newMoveRig allows one transfer at a time, so settle can tell when a move
// goroutine has fully returned (a canceled job reads as finished before that).
func newMoveRig(t *testing.T) *moveRig {
	t.Helper()
	r := &moveRig{t: t, store: dlwNewStore(t), s: streamer.NewForTesting(), rec: &dropRecorder{}, dataDir: t.TempDir(), dstDir: t.TempDir()}
	srv := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) { r.ntfy.Add(1) }))
	t.Cleanup(srv.Close)
	r.w = NewWorker(WorkerConfig{
		Store: r.store, Streamer: r.s, DataDir: r.dataDir, DownloadDir: r.dstDir,
		Tracker: transfer.New(1), NtfyBaseURL: srv.URL, NtfyTopic: "t",
	})
	r.w.moveBackoff = time.Hour // a retry must never be what ends a test
	r.w.drop, r.w.dropSeed = r.rec.drop, r.rec.dropSeed
	r.w.matchesSeed = func(metainfo.Hash) bool { return true }
	r.w.activateSeed = func(context.Context, string) error { r.reseeds.Add(1); return nil }
	r.tor = wholeSpecTorrent(t, "Pack", [][]string{{"a.bin"}, {"b.bin"}})
	r.writeCache("a.bin")
	r.writeCache("b.bin")
	r.done = completions(events.DownloadKindSingle) + completions(events.DownloadKindGroup)
	r.failed = moveFailures(events.DownloadKindSingle) + moveFailures(events.DownloadKindGroup)
	return r
}

func (r *moveRig) cache(name string) string { return filepath.Join(r.dataDir, "Pack", name) }
func (r *moveRig) dst(name string) string   { return filepath.Join(r.dstDir, "Pack", name) }

func (r *moveRig) writeCache(name string) {
	r.t.Helper()
	if err := os.MkdirAll(filepath.Join(r.dataDir, "Pack"), 0o755); err != nil {
		r.t.Fatal(err)
	}
	if err := os.WriteFile(r.cache(name), []byte("zzzz"), 0o600); err != nil {
		r.t.Fatal(err)
	}
}

// row creates an active download of file idx (or the whole torrent), tracked
// and fully downloaded.
func (r *moveRig) row(userID, idx int) (Download, *trackedDL) {
	r.t.Helper()
	ctx := context.Background()
	d, err := r.store.Create(ctx, Download{UserID: userID, InfoHash: r.tor.InfoHash().HexString(), FileIndex: idx, Magnet: "m", Name: "Pack", FileSize: 4})
	if err != nil {
		r.t.Fatal(err)
	}
	if _, err := r.store.PromoteToDownloading(ctx, d.ID); err != nil {
		r.t.Fatal(err)
	}
	td := &trackedDL{id: d.ID, userID: userID, name: "Pack", hash: r.tor.InfoHash(), torrent: r.tor}
	if idx == FileIndexWholeTorrent {
		td.whole = &fakeWhole{completed: 8, length: 8, files: r.tor.Files()}
	} else {
		td.file = r.tor.Files()[idx]
	}
	r.w.mu.Lock()
	r.w.tracked[d.ID] = td
	r.w.mu.Unlock()
	r.s.RegisterDownload("Pack")
	return *d, td
}

func (r *moveRig) startWhole(userID int) Download {
	d, td := r.row(userID, FileIndexWholeTorrent)
	r.w.checkCompletion(d, td)
	return d
}

func (r *moveRig) startPack() (Download, Download) {
	a, ta := r.row(1, 0)
	b, tb := r.row(1, 1)
	g := Group{Key: grpKeyOf(a), UserID: 1, Members: []Download{a, b}}
	r.w.completeGroup(g, groupState{tracked: map[int]*trackedDL{a.ID: ta, b.ID: tb}, hasTracked: true, torrent: r.tor})
	return a, b
}

// remove is what the DELETE handlers do: the row first, then the worker.
func (r *moveRig) remove(d Download) {
	if _, err := r.store.DeleteScoped(context.Background(), d.UserID, d.ID, false); err != nil {
		r.t.Error(err)
	}
	r.w.Remove(d.ID, d.InfoHash)
}

// settle returns once every move submitted so far has returned. Every outcome
// gives up the eviction protection while still holding the transfer slot, so
// "unprotected, then a free slot" means the goroutine ran to its end.
func (r *moveRig) settle() {
	r.t.Helper()
	waitFor(r.t, "the move to release its files", func() bool { return !r.s.IsDownloadProtected("Pack") })
	r.settleSlot()
}

// settleSlot waits for the slot only: enough once the move is known to hold it.
func (r *moveRig) settleSlot() {
	r.t.Helper()
	idle := make(chan struct{})
	r.w.tracker.Submit("probe", "probe", 0, 0, func(j *transfer.Job) { j.Done(); close(idle) })
	select {
	case <-idle:
	case <-time.After(10 * time.Second):
		r.t.Fatal("completion move did not return")
	}
}

func (r *moveRig) wantSilent() {
	r.t.Helper()
	if n := completions(events.DownloadKindSingle) + completions(events.DownloadKindGroup) - r.done; n != 0 {
		r.t.Errorf("%v completions recorded for a deleted download", n)
	}
	if n := moveFailures(events.DownloadKindSingle) + moveFailures(events.DownloadKindGroup) - r.failed; n != 0 {
		r.t.Errorf("%v move failures recorded for a deleted download", n)
	}
	if n := r.ntfy.Load(); n != 0 {
		r.t.Errorf("%d notifications sent for a deleted download", n)
	}
	if r.reseeds.Load() != 0 {
		r.t.Error("a deleted download reached the re-seed step")
	}
	if r.s.IsDownloadProtected("Pack") {
		r.t.Error("eviction protection leaked after the delete")
	}
}

func (r *moveRig) wantAbsent(paths ...string) {
	r.t.Helper()
	for _, p := range paths {
		if fileExists(p) {
			r.t.Errorf("%s should not exist", p)
		}
	}
}

func (r *moveRig) wantPresent(paths ...string) {
	r.t.Helper()
	for _, p := range paths {
		if !fileExists(p) {
			r.t.Errorf("%s should exist", p)
		}
	}
}

// stubRename replaces the src→dst rename for the test. The rig must be settled
// before it returns.
func stubRename(t *testing.T, fn func(src, dst string) error) {
	t.Helper()
	orig := renameFn
	renameFn = fn
	t.Cleanup(func() { renameFn = orig })
}

// gateRename parks the first move right before it touches the destination, then
// makes every move copy across filesystems.
func gateRename(t *testing.T) (entered, release chan struct{}) {
	t.Helper()
	entered, release = make(chan struct{}), make(chan struct{})
	var first atomic.Bool
	stubRename(t, func(string, string) error {
		if first.CompareAndSwap(false, true) {
			close(entered)
			<-release
		}
		return syscall.EXDEV
	})
	return entered, release
}

// CON-2: the row is deleted in the middle of the cross-filesystem copy.
func TestDeleteDuringCopy_StopsMoveAndRemovesPartial(t *testing.T) {
	r := newMoveRig(t)
	stubRename(t, func(string, string) error { return syscall.EXDEV })
	// A FIFO source holds the copy open mid-file for as long as the test wants.
	if err := os.Remove(r.cache("a.bin")); err != nil {
		t.Fatal(err)
	}
	if err := syscall.Mkfifo(r.cache("a.bin"), 0o600); err != nil {
		t.Skipf("no FIFO support: %v", err)
	}
	d := r.startWhole(1)
	src, err := os.OpenFile(r.cache("a.bin"), os.O_WRONLY, 0)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := src.WriteString("zz"); err != nil {
		t.Fatal(err)
	}
	partial := r.dst("a.bin") + partialCopySuffix
	waitFor(t, "partial copy", func() bool { st, err := os.Stat(partial); return err == nil && st.Size() == 2 })

	r.remove(d)
	_, _ = src.WriteString("zz")
	_ = src.Close()
	r.settle()

	r.wantSilent()
	r.wantAbsent(partial, r.dst("a.bin"), r.dst("b.bin"))
	r.wantPresent(r.cache("a.bin"), r.cache("b.bin"))
	if jobs := r.w.tracker.List(1, false); jobs[len(jobs)-1].Status != transfer.StatusCanceled {
		t.Errorf("dock job = %q, want canceled", jobs[len(jobs)-1].Status)
	}
}

// The copy finished but the row vanished before its final update. The moved
// file may be the only copy left, so it stays.
func TestDeleteAfterCopy_EndsSilentlyKeepingTheFile(t *testing.T) {
	r := newMoveRig(t)
	d, td := r.row(1, FileIndexWholeTorrent)
	stubRename(t, func(src, dst string) error {
		err := os.Rename(src, dst)
		if filepath.Base(dst) == "b.bin" {
			r.remove(d)
		}
		return err
	})
	r.w.checkCompletion(d, td)
	r.settle()

	r.wantSilent()
	r.wantPresent(r.dst("a.bin"), r.dst("b.bin"))
	if len(r.rec.dropped) == 0 {
		t.Error("the deleted row's torrent must be dropped once the copy releases it")
	}
}

// Deleted while waiting for a transfer slot: nothing is relocated at all, and a
// file that was already at the destination is left alone.
func TestDeleteWhileQueued_MovesNothing(t *testing.T) {
	r := newMoveRig(t)
	if err := os.MkdirAll(filepath.Dir(r.dst("a.bin")), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(r.dst("a.bin"), []byte("mine"), 0o600); err != nil {
		t.Fatal(err)
	}
	running, free := make(chan struct{}), make(chan struct{})
	r.w.tracker.Submit("busy", "busy", 0, 0, func(j *transfer.Job) { close(running); <-free; j.Done() })
	<-running
	d := r.startWhole(1)
	r.remove(d)
	close(free)
	r.settle()

	r.wantSilent()
	r.wantPresent(r.cache("a.bin"), r.cache("b.bin"), r.dst("a.bin"))
	r.wantAbsent(r.dst("b.bin"))
}

// Deleted between the tick's snapshot and the hand-off: no move is dispatched.
func TestDeleteBeforeHandOff_DispatchesNothing(t *testing.T) {
	r := newMoveRig(t)
	d, td := r.row(1, FileIndexWholeTorrent)
	r.remove(d)
	r.w.checkCompletion(d, td)
	if n := len(r.w.tracker.List(1, true)); n != 0 {
		t.Errorf("%d transfers dispatched for a deleted row", n)
	}
	r.settle()
	r.wantSilent()
	r.wantAbsent(r.dst("a.bin"), r.dst("b.bin"))
}

// A torrent is one unit: deleting one file's row leaves the rest moving.
func TestDeleteOneRowOfMovingPack_KeepsTheRest(t *testing.T) {
	r := newMoveRig(t)
	entered, release := gateRename(t)
	a, b := r.startPack()
	<-entered // parked on a.bin
	r.remove(b)
	if len(r.rec.dropped) != 0 {
		t.Error("the torrent was dropped under the remaining row's move")
	}
	close(release)
	r.settle()

	r.wantPresent(r.dst("a.bin"), r.cache("b.bin"))
	r.wantAbsent(r.dst("b.bin"))
	got, err := r.store.Get(context.Background(), 1, a.ID)
	if err != nil || got.Status != StatusCompleted || got.FilePath != r.dst("a.bin") {
		t.Fatalf("remaining row = %+v, %v; want completed at its destination", got, err)
	}
	if n := completions(events.DownloadKindGroup) + completions(events.DownloadKindSingle) - r.done; n != 1 {
		t.Errorf("completions = %v, want 1", n)
	}
	waitFor(t, "re-seed", func() bool { return r.reseeds.Load() == 1 })
	waitFor(t, "notification", func() bool { return r.ntfy.Load() == 1 })
}

// A batch delete removes the rows one by one; the last one stops the move.
func TestDeleteEveryRowOfMovingPack_StopsTheMove(t *testing.T) {
	r := newMoveRig(t)
	entered, release := gateRename(t)
	a, b := r.startPack()
	<-entered
	r.remove(a)
	r.remove(b)
	close(release)
	r.settle()

	r.wantSilent()
	r.wantAbsent(r.dst("a.bin"), r.dst("b.bin"), r.dst("a.bin")+partialCopySuffix)
	r.wantPresent(r.cache("a.bin"), r.cache("b.bin"))
}

// Every row of a pack vanished after its last file landed.
func TestDeletePackAfterCopy_EndsSilently(t *testing.T) {
	r := newMoveRig(t)
	var rows [2]Download
	ready := make(chan struct{})
	stubRename(t, func(src, dst string) error {
		<-ready
		err := os.Rename(src, dst)
		if filepath.Base(dst) == "b.bin" {
			r.remove(rows[0])
			r.remove(rows[1])
		}
		return err
	})
	rows[0], rows[1] = r.startPack()
	close(ready)
	r.settle()

	r.wantSilent()
	r.wantPresent(r.dst("a.bin"), r.dst("b.bin"))
}

// Two users finish the same torrent: deleting one's row stops only that move,
// and the shared cached files stay protected for the other.
func TestDeleteWhileAnotherUserMovesTheSameTorrent(t *testing.T) {
	r := newMoveRig(t)
	r.w.resolveUsername = func(id int) string { return map[int]string{1: "ann", 2: "bob"}[id] }
	entered, release := gateRename(t)
	ann := r.startWhole(1)
	<-entered
	bob, td := r.row(2, FileIndexWholeTorrent)
	r.w.checkCompletion(bob, td) // queued behind ann's

	r.remove(ann)
	if !r.s.IsDownloadProtected("Pack") {
		t.Error("the other user's move lost the eviction protection")
	}
	close(release)
	r.settle()

	r.wantAbsent(filepath.Join(r.dstDir, "ann", "Pack", "a.bin"))
	r.wantPresent(filepath.Join(r.dstDir, "bob", "Pack", "a.bin"), filepath.Join(r.dstDir, "bob", "Pack", "b.bin"))
	got, err := r.store.Get(context.Background(), 2, bob.ID)
	if err != nil || got.Status != StatusCompleted {
		t.Fatalf("other user's row = %+v, %v; want completed", got, err)
	}
	if r.s.IsDownloadProtected("Pack") {
		t.Error("protection must lapse with the last move")
	}
}

// The Transmission RPC (and a node without a worker) deletes the row only: the
// tick notices and stops the move.
func TestTickCancelsMoveOfRowDeletedElsewhere(t *testing.T) {
	r := newMoveRig(t)
	entered, release := gateRename(t)
	d := r.startWhole(1)
	<-entered
	if err := r.store.Delete(context.Background(), 1, d.ID); err != nil {
		t.Fatal(err)
	}
	r.w.tick()
	close(release)
	r.settle()

	r.wantSilent()
	r.wantAbsent(r.dst("a.bin"), r.dst("a.bin")+partialCopySuffix)
	r.wantPresent(r.cache("a.bin"))
	if len(r.rec.dropped) == 0 {
		t.Error("the torrent must be dropped with the abandoned move")
	}
}

// The delete ends a move waiting out its retry backoff (an hour here).
func TestDeleteDuringBackoff_EndsAtOnce(t *testing.T) {
	for _, pack := range []bool{false, true} {
		r := newMoveRig(t)
		logs := captureLog(t)
		if err := os.Remove(r.cache("a.bin")); err != nil {
			t.Fatal(err)
		}
		var rows []Download
		if pack {
			a, b := r.startPack()
			rows = []Download{a, b}
		} else {
			rows = []Download{r.startWhole(1)}
		}
		waitForLog(t, logs, "attempt 1/")
		for _, d := range rows {
			r.remove(d)
		}
		r.settle()
		r.wantSilent()
	}
}

// The transfers dock keeps its meaning: canceling there fails the live row.
func TestDockCancelStillFailsTheRow(t *testing.T) {
	r := newMoveRig(t)
	entered, release := gateRename(t)
	d := r.startWhole(1)
	<-entered
	if !r.w.tracker.Cancel(r.w.tracker.List(1, false)[0].ID, 1, false) {
		t.Fatal("dock cancel refused")
	}
	close(release)
	r.settle()

	got, err := r.store.Get(context.Background(), 1, d.ID)
	if err != nil || got.Status != StatusFailed || got.Error == "" {
		t.Fatalf("row = %+v, %v; want failed with the cancel reason", got, err)
	}
	r.wantPresent(r.cache("a.bin"))
}
