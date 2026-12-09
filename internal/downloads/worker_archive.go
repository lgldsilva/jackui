package downloads

import (
	"context"
	"errors"
	"log"
	"time"

	"github.com/lgldsilva/jackui/internal/streamer"
)

// unarchiveSeedTimeout bounds the re-activation of an unarchived seed.
const unarchiveSeedTimeout = 90 * time.Second

// Archive stops every torrent activity of a row the user just archived (the
// store already set archived_at), keeping the row and its files:
//
//   - its in-memory state goes like a delete's (pending init cancelled,
//     tracking dropped) but without the tombstone, so an unarchive starts clean;
//   - the torrent stops — downloading or seeding — unless a sibling file or
//     another live row (any owner) still needs it, and its persisted auto-seed
//     and Drive pin go with it (DropSeed) so a reboot does not bring it back;
//   - the files stay protected from the cache GC like a paused row's.
//
// A `moving` row is left to its move goroutine: the post-move reseed re-reads
// archived_at (archivedMeanwhile) and stops the torrent then. Unarchive undoes
// all of it.
func (w *Worker) Archive(d Download) {
	if d.Status == StatusMoving {
		return
	}
	rm := w.removeState(d.ID, d.InfoHash, false)
	defer w.keepFilesProtected(d)
	switch {
	case !rm.haveHash:
		return
	case rm.siblingKeepsTorrent:
		w.reconcileFilePriorities(rm.hash, rm.files)
		return
	case w.otherRowNeeds(d):
		return
	}
	if w.dropSeed == nil {
		w.dropTorrent(rm.hash)
		return
	}
	if err := w.dropSeed(rm.hash); err != nil && !errors.Is(err, streamer.ErrTorrentNotActive) {
		// A viewer still holds it: the idle reaper reclaims it later, and
		// nothing re-activates an archived row meanwhile.
		log.Printf("downloads: archive #%d %q: torrent kept for now: %v", d.ID, d.Name, err)
	}
}

// Unarchive resumes a row the user just unarchived (archived_at cleared):
// a queued/downloading row is picked up by the next tick like any other, a
// paused/failed one stays as it was, and a completed row seeds again under the
// boot auto-seed rules (seed-tracker or kept Drive seed, not seed-stopped).
func (w *Worker) Unarchive(d Download) {
	if w.streamer == nil || w.activateSeed == nil || !shouldAutoSeed(d, w.streamer.MatchesSeedTrackerCached) {
		return
	}
	w.pinKeptSeed(d, parseHash(d.InfoHash))
	w.doneWG.Add(1)
	go func() {
		defer w.doneWG.Done()
		ctx, cancel := context.WithTimeout(w.readCtx(), unarchiveSeedTimeout)
		defer cancel()
		if err := w.activateSeed(ctx, d.SeedSource()); err != nil {
			log.Printf("downloads: unarchive #%d %q: reseed failed: %v", d.ID, d.Name, err)
		}
	}()
}

// otherRowNeeds reports whether another live row still needs d's torrent. A
// failed read keeps the torrent: stopping someone else's transfer is worse
// than an archived row seeding until the next restart.
func (w *Worker) otherRowNeeds(d Download) bool {
	if w.store == nil {
		return false
	}
	other, err := w.store.OtherLiveRow(w.readCtx(), d.InfoHash, d.ID)
	if err != nil {
		log.Printf("downloads: archive #%d: check other rows: %v", d.ID, err)
		return true
	}
	return other
}

// keepFilesProtected re-registers the archived row's eviction protection
// exactly as the boot pass does for an inactive row (registerExistingDownloads):
// partial data in the cache must survive until the row resumes. Completed rows
// moved out of the cache (downloadDir set) and failed rows need none.
func (w *Worker) keepFilesProtected(d Download) {
	if w.streamer == nil || d.Name == "" || d.Status == StatusFailed {
		return
	}
	if d.Status == StatusCompleted && w.downloadDir != "" {
		return
	}
	w.streamer.RegisterDownload(d.Name)
}

// archivedMeanwhile re-reads whether row id was archived after the tick that
// completed it read it. A failed read answers false (the pre-archive
// behaviour).
func (w *Worker) archivedMeanwhile(id int) bool {
	if w.store == nil {
		return false
	}
	archived, err := w.store.IsArchived(w.readCtx(), id)
	return err == nil && archived
}
