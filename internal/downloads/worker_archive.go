package downloads

import (
	"context"
	"errors"
	"log"
	"time"

	"github.com/anacrolix/torrent"
	"github.com/anacrolix/torrent/metainfo"

	"github.com/lgldsilva/jackui/internal/streamer"
)

// unarchiveSeedTimeout bounds the re-activation of an unarchived seed.
const unarchiveSeedTimeout = 90 * time.Second

// An archived row must hold no torrent activity and must keep its data. The
// model, end to end:
//
//   - Its data is RETAINED (streamer.RetainFiles): protected from the cache GC
//     but invisible to every keep-alive guard, so nothing an archived row holds
//     can keep a torrent downloading or seeding (a registered download name
//     would: ReleaseViewer, the idle reaper and drop all skip it).
//   - Its torrent is QUIESCED (quiesce): dropped with its persisted auto-seed
//     unless a sibling file or another live row still needs it.
//   - The archive SWEEP (sweepArchived, every archiveSweepTicks on the
//     primary's tick) re-derives both from the DB: it rebuilds the retained set
//     (so a deleted/unarchived row's retention never leaks) and quiesces again
//     any archived row whose torrent is (still or again) loaded — a drop a
//     viewer refused, an init that finished after the archive, an archive made
//     on an edge node where no worker runs.
//
// Archive, Unarchive and the sweep are serialized by archiveMu, so a sweep
// that read the DB just before an (un)archive committed cannot undo it.

// Archive stops every torrent activity of a row the user just archived (the
// store already set archived_at), keeping the row and its files. Its
// in-memory state goes like a delete's but without the tombstone, so an
// unarchive starts clean. A `moving` row is left to its move goroutine: the
// post-move reseed re-reads archived_at (archivedMeanwhile) and stops the
// torrent then.
func (w *Worker) Archive(d Download) {
	w.archiveMu.Lock()
	defer w.archiveMu.Unlock()
	w.archiveLocked(d)
}

// archiveLocked is Archive under archiveMu (the sweep calls it directly).
func (w *Worker) archiveLocked(d Download) {
	if d.Status == StatusMoving {
		return
	}
	if w.streamer != nil && archivedRetention(d, w.downloadDir) {
		w.streamer.RetainFiles(d.Name)
	}
	quiet := w.quiesce(d)
	w.mu.Lock()
	if quiet {
		w.quiesced[d.ID] = struct{}{}
	} else {
		delete(w.quiesced, d.ID)
	}
	w.mu.Unlock()
}

// quiesce tears down d's in-memory state and stops its torrent unless
// something live still needs it. It reports false when the torrent could not
// be stopped yet (a viewer holds it), so the sweep retries.
func (w *Worker) quiesce(d Download) bool {
	rm := w.removeState(d.ID, d.InfoHash, false)
	switch {
	case !rm.haveHash:
		return true
	case rm.siblingKeepsTorrent:
		w.reconcileFilePriorities(rm.hash, rm.files)
		return true
	case w.otherRowNeeds(d):
		return true
	}
	w.demoteProtection(d.Name, rm.hash, d.ID)
	return w.stopArchivedTorrent(d, rm.hash, rm.files)
}

// demoteProtection turns a keep-alive registration of name into a retention
// when no tracked row or in-flight init still drives it. Reached only when no
// live row needs the torrent, so whoever still holds the name (a paused
// sibling registered at boot) only needs its data kept, not the torrent.
func (w *Worker) demoteProtection(name string, h metainfo.Hash, id int) {
	if w.streamer == nil || name == "" {
		return
	}
	w.mu.Lock()
	inUse := w.protectionInUseLocked(name, h, id)
	w.mu.Unlock()
	if !inUse {
		w.streamer.DemoteDownload(name)
	}
}

// stopArchivedTorrent drops the torrent and its persisted auto-seed and Drive
// pin (DropSeed, so a reboot does not bring it back). When a viewer refuses
// the drop, the persisted seed is already gone; the torrent stops fetching
// (idleArchivedTorrent) and the sweep retries the drop until the viewer
// leaves.
func (w *Worker) stopArchivedTorrent(d Download, h metainfo.Hash, files []*torrent.File) bool {
	if w.dropSeed == nil {
		w.dropTorrent(h)
		return true
	}
	err := w.dropSeed(h)
	if err == nil || errors.Is(err, streamer.ErrTorrentNotActive) {
		return true
	}
	log.Printf("downloads: archive #%d %q: torrent kept for now, retrying: %v", d.ID, d.Name, err)
	w.idleArchivedTorrent(h, files)
	return false
}

// idleArchivedTorrent stops a still-loaded torrent nobody live wants from
// fetching more data: piece priorities (a whole-torrent row's DownloadAll) and
// file priorities go to none. A viewer's reader keeps its own read-ahead.
func (w *Worker) idleArchivedTorrent(h metainfo.Hash, files []*torrent.File) {
	if w.streamer != nil && w.streamer.Client() != nil {
		if t, ok := w.streamer.Client().Torrent(h); ok && t.Info() != nil {
			t.CancelPieces(0, t.NumPieces())
			files = t.Files()
		}
	}
	w.reconcileFilePriorities(h, files)
}

// Unarchive resumes a row the user just unarchived (archived_at cleared):
// a queued/downloading row is picked up by the next tick like any other, a
// paused/failed one stays as it was, and a completed row seeds again under the
// boot auto-seed rules (seed-tracker or kept Drive seed, not seed-stopped).
// The data retention lapses at the next sweep.
func (w *Worker) Unarchive(d Download) {
	w.archiveMu.Lock()
	defer w.archiveMu.Unlock()
	w.mu.Lock()
	delete(w.quiesced, d.ID)
	w.mu.Unlock()
	if w.streamer == nil || w.activateSeed == nil || !shouldAutoSeed(d, w.streamer.MatchesSeedTrackerCached) {
		return
	}
	w.pinKeptSeed(d, parseHash(d.InfoHash))
	w.doneWG.Add(1)
	go w.reactivateSeed(d)
}

// reactivateSeed re-adds an unarchived completed row's torrent. A row archived
// again while that ran is quiesced right after, so it does not seed while
// archived.
func (w *Worker) reactivateSeed(d Download) {
	defer w.doneWG.Done()
	ctx, cancel := context.WithTimeout(w.readCtx(), unarchiveSeedTimeout)
	defer cancel()
	if err := w.activateSeed(ctx, d.SeedSource()); err != nil {
		log.Printf("downloads: unarchive #%d %q: reseed failed: %v", d.ID, d.Name, err)
	}
	if w.archivedMeanwhile(d.ID) {
		w.Archive(d)
	}
}

// otherRowNeeds reports whether another live row still needs d's torrent. A
// failed read keeps the torrent: stopping someone else's transfer is worse
// than an archived row seeding until the sweep retries.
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

// archivedRetention reports whether an archived row has data in the cache to
// keep: like the boot pass for an inactive row, except completed rows moved
// out of the cache (downloadDir set) and failed rows, which have none.
func archivedRetention(d Download, downloadDir string) bool {
	if d.Name == "" || d.Status == StatusFailed {
		return false
	}
	return d.Status != StatusCompleted || downloadDir == ""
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
