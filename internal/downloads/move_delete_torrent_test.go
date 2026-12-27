package downloads

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"

	"github.com/anacrolix/torrent/metainfo"

	"github.com/lgldsilva/jackui/internal/ai"
	"github.com/lgldsilva/jackui/internal/config"
	"github.com/lgldsilva/jackui/internal/transfer"
)

func (r *moveRig) drops() int {
	r.rec.mu.Lock()
	defer r.rec.mu.Unlock()
	return len(r.rec.dropped)
}

func (r *moveRig) setStatus(d Download, status string) {
	r.t.Helper()
	if err := r.store.SetStatus(context.Background(), d.UserID, d.ID, status); err != nil {
		r.t.Fatal(err)
	}
}

// startPackPausing hands a pack off whose FIRST member was paused after the
// tick listed it: only the second one moves.
func (r *moveRig) startPackPausing() (paused, moving Download, pausedTD *trackedDL) {
	paused, pausedTD = r.row(1, 0)
	moving, tb := r.row(1, 1)
	r.setStatus(paused, StatusPaused)
	r.w.mu.Lock()
	delete(r.w.tracked, paused.ID)
	r.w.mu.Unlock()
	g := Group{Key: grpKeyOf(paused), UserID: 1, Members: []Download{paused, moving}}
	r.w.completeGroup(g, groupState{tracked: map[int]*trackedDL{paused.ID: pausedTD, moving.ID: tb}, hasTracked: true, torrent: r.tor})
	return paused, moving, pausedTD
}

// The deleted row's move settles on that row, never on a pack member that was
// not in the move and is downloading again.
func TestAbandonPackMove_SparesMemberOutsideTheMove(t *testing.T) {
	for _, afterCopy := range []bool{false, true} {
		r := newMoveRig(t)
		var paused, moving Download
		var td *trackedDL
		entered, ready := make(chan struct{}, moveMaxAttempts), make(chan struct{})
		stubRename(t, func(src, dst string) error {
			entered <- struct{}{}
			<-ready
			if !afterCopy {
				r.remove(moving)
				return errors.New("cut")
			}
			err := os.Rename(src, dst)
			r.remove(moving)
			return err
		})
		paused, moving, td = r.startPackPausing()
		<-entered
		// Resumed while its sibling moves: active and tracked again.
		r.setStatus(paused, StatusDownloading)
		r.w.mu.Lock()
		r.w.tracked[paused.ID] = td
		r.w.mu.Unlock()
		close(ready)
		r.settleSlot()

		if !r.s.IsDownloadProtected("Pack") {
			t.Errorf("afterCopy=%v: the live member lost its eviction protection", afterCopy)
		}
		if n := r.drops(); n != 0 {
			t.Errorf("afterCopy=%v: torrent dropped %d times under the live member", afterCopy, n)
		}
	}
}

// Same, with the resumed member only waiting in the queue: nothing in memory
// speaks for it, the database does.
func TestAbandonPackMove_SparesQueuedMember(t *testing.T) {
	r := newMoveRig(t)
	entered, release := gateRename(t)
	paused, moving, _ := r.startPackPausing()
	<-entered
	r.setStatus(paused, StatusQueued)
	if err := r.store.Delete(context.Background(), 1, moving.ID); err != nil {
		t.Fatal(err)
	}
	r.w.cancelDeletedMoves()
	close(release)
	r.settleSlot()
	if n := r.drops(); n != 0 {
		t.Errorf("torrent dropped %d times under the queued member", n)
	}
}

// A delete landing while the finished download is being re-added to seed.
func TestDeleteDuringReseed_DropsTheTorrentAgain(t *testing.T) {
	for _, activation := range []error{nil, context.DeadlineExceeded} {
		r := newMoveRig(t)
		d, td := r.row(1, FileIndexWholeTorrent)
		r.w.activateSeed = func(context.Context, string) error {
			r.remove(d)
			r.rec.mu.Lock()
			r.rec.dropped = nil // Remove found nothing loaded yet
			r.rec.mu.Unlock()
			return activation
		}
		r.w.checkCompletion(d, td)
		r.settle()
		if r.drops() != 1 {
			t.Errorf("activation=%v: drops after the re-seed = %d, want 1", activation, r.drops())
		}
	}
}

// Another user's finished row keeps the torrent only when it seeds it.
func TestAbandonMove_OtherCompletedRow(t *testing.T) {
	for _, seeds := range []bool{true, false} {
		r := newMoveRig(t)
		r.w.matchesSeed = func(metainfo.Hash) bool { return seeds }
		other, _ := r.row(2, FileIndexWholeTorrent)
		r.w.mu.Lock()
		delete(r.w.tracked, other.ID)
		r.w.mu.Unlock()
		r.setStatus(other, StatusCompleted)
		d := Download{ID: other.ID + 1, UserID: 1, InfoHash: other.InfoHash, Name: "Pack"}
		r.w.dropDeletedTorrent(d)
		if kept := r.drops() == 0; kept != seeds {
			t.Errorf("seeds=%v: kept=%v", seeds, kept)
		}
	}
}

// A torrent pinned as a kept seed (a Drive copy) counts as seeding.
func TestAbandonMove_KeepsPinnedSeedOfAnotherRow(t *testing.T) {
	r := newMoveRig(t)
	r.w.matchesSeed = func(metainfo.Hash) bool { return false }
	other, _ := r.row(2, FileIndexWholeTorrent)
	r.setStatus(other, StatusCompleted)
	r.s.PinSeed(r.tor.InfoHash())
	r.w.dropDeletedTorrent(Download{ID: other.ID + 1, UserID: 1, InfoHash: other.InfoHash})
	if r.drops() != 0 {
		t.Error("a pinned seed of another row was dropped")
	}
}

// A read error must keep the torrent: another row may need it.
func TestAbandonMove_ReadErrorKeepsTheTorrent(t *testing.T) {
	r := newMoveRig(t)
	d, _ := r.row(1, FileIndexWholeTorrent)
	if err := r.store.db.Close(); err != nil {
		t.Fatal(err)
	}
	r.w.dropDeletedTorrent(d)
	if r.drops() != 0 {
		t.Error("torrent dropped without knowing who else needs it")
	}
}

// Two users' moves of one torrent, both rows deleted behind the worker's back
// and both ending at once: neither may leave the drop to the other.
func TestAbandonTwoMovesOfOneTorrent_DropsIt(t *testing.T) {
	r := newMoveRig(t)
	hash := r.tor.InfoHash().HexString()
	r.w.beginMove("Pack", hash, 1)
	r.w.beginMove("Pack", hash, 2)
	r.w.abandonMove(Download{ID: 1, UserID: 1, InfoHash: hash}, "Pack", nil)
	r.w.abandonMove(Download{ID: 2, UserID: 2, InfoHash: hash}, "Pack", nil)
	if r.drops() == 0 {
		t.Error("nobody dropped the torrent")
	}
}

// Removing another user's tracked row must not expose the files being moved.
func TestRemoveTrackedRow_KeepsProtectionOfRunningMove(t *testing.T) {
	r := newMoveRig(t)
	entered, release := gateRename(t)
	r.startWhole(1)
	<-entered
	other, _ := r.row(2, FileIndexWholeTorrent)
	r.remove(other)
	if !r.s.IsDownloadProtected("Pack") {
		t.Error("the running move lost the eviction protection")
	}
	close(release)
	r.settle()
}

// renamingRig completes a single video with an AI client whose provider calls
// back on every request.
func renamingRig(t *testing.T, onAI func()) (*moveRig, Download, func()) {
	t.Helper()
	r := newMoveRig(t)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		onAI()
		http.Error(w, "nope", http.StatusInternalServerError)
	}))
	t.Cleanup(srv.Close)
	r.w.aiClient = ai.New(config.AIConfig{
		Enabled: true, Providers: map[string]config.AIProvider{"test": {BaseURL: srv.URL}},
		Chain: []config.AIChainSlot{{Provider: "test", Model: "m"}},
	})
	const file = "Inception.2010.1080p.mkv"
	r.writeCache(file)
	d, _ := r.row(1, 0)
	r.w.mu.Lock()
	delete(r.w.tracked, d.ID)
	r.w.mu.Unlock()
	return r, d, func() {
		job := r.w.tracker.Start("Pack", "download-move", 1, 4)
		startFixtureMove(t, r.w.store, d.ID)
		r.w.runCompletionMove(d, "Pack", []string{"Pack/" + file}, false, 4, job)
	}
}

// Deleted right after completing: its file is not renamed any more.
func TestDeleteBeforeAIRename_LeavesTheFileInPlace(t *testing.T) {
	asked := false
	r, d, run := renamingRig(t, func() { asked = true })
	r.w.tracker.SetOnChange(func(int) {
		if jobs := r.w.tracker.List(1, false); jobs[0].Status == transfer.StatusDone {
			r.remove(d)
		}
	})
	run()
	if asked {
		t.Error("the AI rename ran for a deleted download")
	}
	r.wantPresent(filepath.Join(r.dstDir, "Pack", "Inception.2010.1080p.mkv"))
	if r.reseeds.Load() != 0 {
		t.Error("a deleted download was re-seeded")
	}
}

// Deleted while the AI answers: the re-seed that follows is skipped.
func TestDeleteDuringAIRename_IsNotReseeded(t *testing.T) {
	var del func()
	r, d, run := renamingRig(t, func() { del() })
	del = func() { r.remove(d) }
	run()
	if r.reseeds.Load() != 0 {
		t.Error("a deleted download was re-seeded")
	}
}
