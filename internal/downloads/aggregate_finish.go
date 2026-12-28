package downloads

import (
	"context"
	"errors"
	"fmt"
	"log"
	"time"

	"github.com/lgldsilva/jackui/internal/metrics/events"
	"github.com/lgldsilva/jackui/internal/transfer"
)

// runGroupCompletionMove relocates each selected file to its OWN destination
// (preserving the torrent's internal tree) off the tick, sets EACH member's
// file_path to its own moved file (item 6: never the bare torrent dir), then
// finalizes the moved rows to `completed` (status-guarded). On a persistent move
// error (after moveMaxAttempts retries) the moved rows go `failed`; an app
// shutdown mid-retry leaves them `moving` for boot rescue. Rows deleted during
// the move are left out of the outcome, which is silent when none survived.
// Multi-file groups never AI-rename.
func (w *Worker) runGroupCompletionMove(g Group, name string, movers []groupMover, total int64, job *transfer.Job) {
	err := w.attemptGroupMove(g, name, movers, job)
	if errors.Is(err, errMoveShutdown) {
		return // leave rows `moving` for boot rescue
	}
	if err == nil {
		w.finishGroupMove(g, name, movers, total, job)
		return
	}
	left := w.survivingMovers(movers)
	if len(left) == 0 {
		w.abandonGroupMove(name, movers, job)
		return
	}
	w.failGroupMove(g, name, left, job, err)
}

// abandonGroupMove settles on a row that WAS in the move: the group may also
// hold a member that was not (paused at the hand-off) and is live again.
func (w *Worker) abandonGroupMove(name string, movers []groupMover, job *transfer.Job) {
	w.endGroupMove(movers)
	w.abandonMove(movers[0].row, name, job)
}

// attemptGroupMove is moveGroupFiles with bounded retries, like
// attemptCompletionMove: errMoveShutdown when the app stops between attempts.
func (w *Worker) attemptGroupMove(g Group, name string, movers []groupMover, job *transfer.Job) error {
	var err error
	for attempt := 1; attempt <= moveMaxAttempts; attempt++ {
		if job.Canceled() {
			return errTransferCanceled
		}
		if err = w.moveGroupFiles(g, name, movers, job); err == nil {
			return nil
		}
		log.Printf("downloads: group %s move attempt %d/%d: %v", g.Key, attempt, moveMaxAttempts, err)
		if attempt == moveMaxAttempts {
			break
		}
		select {
		case <-w.stop:
			return errMoveShutdown
		case <-job.Context().Done(): // canceled: the next pass ends at once
		case <-time.After(time.Duration(attempt) * w.moveBackoff):
		}
	}
	return err
}

// endGroupMove closes the move's bookkeeping once its rows are settled, so its
// own registration does not hold the eviction protection it is releasing.
func (w *Worker) endGroupMove(movers []groupMover) {
	if len(movers) > 0 {
		w.endMove(movers[0].move)
	}
}

func (w *Worker) failGroupMove(g Group, name string, movers []groupMover, job *transfer.Job, err error) {
	for _, mv := range movers {
		if e := w.store.SetError(w.writeCtx(), mv.row.UserID, mv.row.ID, "move failed: "+err.Error()); e != nil {
			log.Printf("downloads: mark group move-failed #%d: %v", mv.row.ID, e)
		}
	}
	job.Fail(err)
	log.Printf("downloads: group %s move failed: %v", g.Key, err)
	events.DownloadMoveFailed(events.DownloadKindGroup)
	// Mirror the single-row failure path: an errored group no longer needs
	// eviction protection (it stayed pinned until restart).
	w.endGroupMove(movers)
	w.releaseProtection(name, parseHash(g.Members[0].InfoHash), -1)
}

func (w *Worker) finishGroupMove(g Group, name string, movers []groupMover, total int64, job *transfer.Job) {
	ids := make([]int, 0, len(movers))
	for _, mv := range movers {
		ids = append(ids, mv.row.ID)
	}
	completed, err := w.store.CompleteGroup(w.writeCtx(), ids)
	if err != nil {
		log.Printf("downloads: set group %s completed: %v", g.Key, err)
		job.Fail(err)
		return
	}
	// Settled on who is left AFTER the update: a row can go at any point of it.
	left := w.survivingMovers(movers)
	if len(left) == 0 {
		w.abandonGroupMove(name, movers, job)
		return
	}
	w.endGroupMove(movers)
	movers = completedMovers(left, completed)
	if len(movers) == 0 {
		w.cancelTransfer(job)
		w.releaseProtection(name, parseHash(left[0].row.InfoHash), -1)
		return
	}
	if len(movers) != len(ids) {
		total = 0
		for _, mv := range movers {
			total += mv.length
		}
	}
	w.releaseProtection(name, parseHash(g.Members[0].InfoHash), -1)
	job.Done()
	log.Printf("downloads: completed group %s %q (%d files)", g.Key, name, len(movers))
	events.DownloadCompleted(events.DownloadKindGroup)
	// Whole-torrent groups skip AI-rename (renamed=false): the rename chain targets
	// a single media file, not a tree — so there's no moved-file handle to release.
	go w.reseedAfterCompletion(movers[0].row, false)
	body := fmt.Sprintf("%s · %d files · %.2f MB", name, len(movers), float64(total)/1048576)
	go w.sendNtfy(context.Background(), "Download completed: "+name, body, "white_check_mark,torrent")
}

func completedMovers(left []groupMover, ids []int) []groupMover {
	done := make(map[int]bool, len(ids))
	for _, id := range ids {
		done[id] = true
	}
	out := make([]groupMover, 0, len(ids))
	for _, mv := range left {
		if done[mv.row.ID] {
			out = append(out, mv)
		}
	}
	return out
}
