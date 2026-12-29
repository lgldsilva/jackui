package downloads

import (
	"context"
	"os"
	"testing"

	"github.com/lgldsilva/jackui/internal/streamer"
	"github.com/lgldsilva/jackui/internal/transfer"
)

func registryWorker(t *testing.T) *Worker {
	t.Helper()
	return NewWorker(WorkerConfig{Store: dlwNewStore(t), Streamer: streamer.NewForTesting(), DataDir: t.TempDir(), Tracker: transfer.New()})
}

// The row is deleted while its job is still being submitted: binding the job
// finds the move abandoned and cancels it.
func TestBindMoveJob_CancelsWhenAlreadyDeleted(t *testing.T) {
	w := registryWorker(t)
	mv := w.beginMove("Pack", testHashHex, 1, 2)
	w.cancelMoveOf(1)
	if !w.leftMove(mv, 1) || w.leftMove(mv, 2) {
		t.Fatal("only the deleted row should have left the move")
	}
	w.cancelMoveOf(2)
	job := w.tracker.Start("Pack", "download-move", 1, 1)
	w.bindMoveJob(mv, job)
	if !job.Canceled() {
		t.Fatal("job of an abandoned move must be canceled")
	}
	w.cancelMoveOf(2) // a second delete of the same row is a no-op
}

// An older move ending late must not unregister the one that replaced it.
func TestEndMove_LeavesNewerMoveRegistered(t *testing.T) {
	w := registryWorker(t)
	old := w.beginMove("Pack", testHashHex, 1)
	newer := w.beginMove("Pack", testHashHex, 1)
	w.endMove(old)
	w.releaseMoveRows(old, 1)
	job := w.tracker.Start("Pack", "download-move", 1, 1)
	w.bindMoveJob(newer, job)
	w.cancelMoveOf(1)
	if !job.Canceled() {
		t.Fatal("the newer move lost its registration")
	}
}

// Two moves of one torrent: whichever gives up its files LAST releases the
// protection, even while the other goroutine is still renaming or re-seeding.
func TestReleaseProtection_LastReadingMoveReleases(t *testing.T) {
	w := registryWorker(t)
	w.streamer.RegisterDownload("Pack")
	w.beginMove("Pack", testHashHex, 1)
	w.beginMove("Pack", testHashHex, 2)
	h := parseHash(testHashHex)

	w.releaseProtection("Pack", h, 1)
	if !w.streamer.IsDownloadProtected("Pack") {
		t.Fatal("row 2 is still copying")
	}
	w.releaseProtection("Pack", h, 2)
	if w.streamer.IsDownloadProtected("Pack") {
		t.Fatal("nobody reads the files anymore")
	}
	w.mu.Lock()
	defer w.mu.Unlock()
	if !w.moveHoldsLocked(h, 1) || w.moveHoldsLocked(parseHash(""), 1) {
		t.Fatal("a move that has not ended still settles the torrent")
	}
}

// A group's rows are owned from the dispatch on, so the stuck-moving sweep must
// not re-dispatch a healthy long copy.
func TestSweepStuckMoving_LeavesGroupMoveAlone(t *testing.T) {
	r := newMoveRig(t)
	entered, release := gateRename(t)
	a, _ := r.startPack()
	<-entered
	r.w.sweepStuckMoving()
	got, err := r.store.Get(context.Background(), 1, a.ID)
	close(release)
	r.settle()
	if err != nil || got.Status != StatusMoving {
		t.Fatalf("row = %+v, %v; want still moving", got, err)
	}
}

// A database error must never pass for "the row was deleted".
func TestDeletedRows_ReadErrorMeansNotDeleted(t *testing.T) {
	r := newMoveRig(t)
	d, td := r.row(1, FileIndexWholeTorrent)
	if err := r.store.db.Close(); err != nil {
		t.Fatal(err)
	}
	if r.w.rowDeleted(d.ID) {
		t.Error("a failed read reported the row as deleted")
	}
	if _, err := r.store.FinishMove(context.Background(), 1, d.ID); err == nil {
		t.Error("FinishMove swallowed the database error")
	}
	r.w.checkCompletion(d, td)
	r.w.mu.Lock()
	registered, tracked := len(r.w.moves), len(r.w.tracked)
	r.w.mu.Unlock()
	if registered != 0 || tracked != 1 {
		t.Errorf("moves=%d tracked=%d; a failed hand-off must be retried by the next tick", registered, tracked)
	}
}

// Deleted after it was announced, while the rename/re-seed tail still runs: the
// torrent must not come back.
func TestDeleteAfterCompletion_IsNotReseeded(t *testing.T) {
	r := newMoveRig(t)
	d, td := r.row(1, FileIndexWholeTorrent)
	r.w.tracker.SetOnChange(func(int) {
		if jobs := r.w.tracker.List(1, false); jobs[len(jobs)-1].Status == transfer.StatusDone { // oldest = the move
			if err := r.store.Delete(context.Background(), 1, d.ID); err != nil {
				t.Error(err)
			}
		}
	})
	r.w.checkCompletion(d, td)
	r.settle()
	if r.reseeds.Load() != 0 {
		t.Error("a deleted download reached the re-seed step")
	}
	if len(r.rec.dropped) != 1 {
		t.Errorf("drops = %d, want 1", len(r.rec.dropped))
	}
}

// A pack move cut by a shutdown stays `moving` for the boot rescue.
func TestGroupMove_ShutdownDuringBackoffKeepsRowsMoving(t *testing.T) {
	r := newMoveRig(t)
	logs := captureLog(t)
	if err := os.Remove(r.cache("a.bin")); err != nil {
		t.Fatal(err)
	}
	a, _ := r.startPack()
	waitForLog(t, logs, "attempt 1/")
	close(r.w.stop)
	// The rows go back to unowned only when the move goroutine returns.
	waitFor(t, "the move to return", func() bool {
		r.w.mu.Lock()
		defer r.w.mu.Unlock()
		return len(r.w.moves) == 0
	})
	got, err := r.store.Get(context.Background(), 1, a.ID)
	if err != nil || got.Status != StatusMoving {
		t.Fatalf("row = %+v, %v; want moving", got, err)
	}
	if !r.s.IsDownloadProtected("Pack") {
		t.Error("the files still to be moved lost their protection")
	}
}

// A pack hand-off the database refuses is retried by the next tick.
func TestCompleteGroup_FailedHandOffRegistersNothing(t *testing.T) {
	r := newMoveRig(t)
	a, ta := r.row(1, 0)
	b, tb := r.row(1, 1)
	if err := r.store.db.Close(); err != nil {
		t.Fatal(err)
	}
	g := Group{Key: grpKeyOf(a), UserID: 1, Members: []Download{a, b}}
	r.w.completeGroup(g, groupState{tracked: map[int]*trackedDL{a.ID: ta, b.ID: tb}, hasTracked: true, torrent: r.tor})
	if !r.w.isTrackedForTest(a.ID) || !r.w.isTrackedForTest(b.ID) || len(r.w.moves) != 0 {
		t.Error("the rows must stay tracked and unowned by any move")
	}
}

func startFixtureMove(t *testing.T, s *Store, ids ...int) {
	t.Helper()
	for _, id := range ids {
		if _, err := s.PromoteToDownloading(t.Context(), id); err != nil {
			t.Fatal(err)
		}
		if ok, err := s.StartMove(t.Context(), 1, id); err != nil || !ok {
			t.Fatalf("start move #%d: %v, %v", id, ok, err)
		}
	}
}
