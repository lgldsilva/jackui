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
//     primary, off the tick goroutine) re-derives both from the DB, one
//     torrent at a time: it rebuilds the retained set (archived data plus the
//     demoted names a paused live row still needs, so nothing leaks and
//     nothing live loses protection), quiesces again any torrent with an
//     archived row that is loaded again and not held by a live row — a drop a
//     viewer refused, an init that finished after the archive, an archive made
//     on an edge node where no worker runs — and resumes rows unarchived
//     where no worker runs.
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

// archiveLocked is Archive under archiveMu. Another file of a torrent that
// is already stopped for archived rows (and still unloaded) costs nothing
// but the in-memory teardown — archiving a whole pack row by row does not
// read the DB or drop once per file.
func (w *Worker) archiveLocked(d Download) {
	if d.Status == StatusMoving {
		return
	}
	if w.streamer != nil && archivedRetention(d, w.downloadDir) {
		w.streamer.RetainFiles(d.Name)
	}
	h := parseHash(d.InfoHash)
	w.mu.Lock()
	_, quiet := w.arch.quiet[h]
	w.mu.Unlock()
	if quiet && !w.loaded(h) {
		w.releaseArchived(d, h)
		w.markQuiesced([]Download{d}, h, true, false)
		return
	}
	w.quiesceGroup([]Download{d})
}

// quiesceGroup tears down the in-memory state of a torrent's archived rows
// and stops the torrent once, unless a tracked sibling file or another live
// row still needs it (then it is "held": loaded is no reason to look again).
// A drop a viewer refuses leaves the rows un-quiesced, so the sweep retries.
func (w *Worker) quiesceGroup(group []Download) {
	d := group[0]
	h := parseHash(d.InfoHash)
	var files []*torrent.File
	for _, r := range group {
		files = append(files, w.releaseArchived(r, h)...)
	}
	switch {
	case h == (metainfo.Hash{}):
		w.markQuiesced(group, h, true, false)
	case w.hashTracked(h) || w.otherRowNeeds(d):
		w.reconcileFilePriorities(h, files)
		w.markQuiesced(group, h, true, true)
	default:
		for _, name := range distinctNames(group) {
			w.demoteProtection(name, h, d.ID)
		}
		w.markQuiesced(group, h, w.stopArchivedTorrent(d, h, files), false)
	}
}

// A rotated row may have claimed a different torrent. Release its priorities
// on the actual handle, keeping the archive sweep grouped by the stored hash.
func (w *Worker) releaseArchived(d Download, stored metainfo.Hash) []*torrent.File {
	rm := w.removeState(d.ID, d.InfoHash, false)
	if rm.haveHash && rm.hash != stored {
		w.reconcileFilePriorities(rm.hash, rm.files)
		return nil
	}
	return rm.files
}

// markQuiesced records the outcome of quiescing a torrent's archived rows.
func (w *Worker) markQuiesced(group []Download, h metainfo.Hash, quiet, held bool) {
	w.mu.Lock()
	defer w.mu.Unlock()
	for _, d := range group {
		if quiet {
			w.arch.quiesced[d.ID] = struct{}{}
		} else {
			delete(w.arch.quiesced, d.ID)
		}
	}
	if h == (metainfo.Hash{}) {
		return
	}
	if held {
		w.arch.held[h] = struct{}{}
	} else {
		delete(w.arch.held, h)
	}
	if quiet && !held {
		w.arch.quiet[h] = struct{}{}
	} else {
		delete(w.arch.quiet, h)
	}
}

// hashTracked reports whether a tracked row or in-flight init still drives h.
func (w *Worker) hashTracked(h metainfo.Hash) bool {
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.hashTrackedLocked(h) || w.pendingSiblingLocked(h, -1)
}

func distinctNames(group []Download) []string {
	seen := make(map[string]bool, len(group))
	var out []string
	for _, d := range group {
		if d.Name != "" && !seen[d.Name] {
			seen[d.Name] = true
			out = append(out, d.Name)
		}
	}
	return out
}

// demoteProtection turns a keep-alive registration of name into a retention
// when no tracked row or in-flight init still drives it. Reached only when no
// live row needs the torrent, so whoever still holds the name (a paused
// sibling registered at boot) only needs its data kept, not the torrent; the
// sweep keeps the name retained while such a row needs it (arch.demoted).
func (w *Worker) demoteProtection(name string, h metainfo.Hash, id int) {
	if w.streamer == nil || name == "" || !w.streamer.HoldsDownload(name) {
		return
	}
	w.mu.Lock()
	inUse := w.protectionInUseLocked(name, h, id)
	if !inUse {
		w.arch.demoted[name] = struct{}{}
	}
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
			w.streamer.SetWholeWanted(h, false)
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
	w.unarchiveLocked(d)
}

// unarchiveLocked is Unarchive under archiveMu (the sweep calls it for rows
// unarchived where no worker runs).
func (w *Worker) unarchiveLocked(d Download) {
	h := parseHash(d.InfoHash)
	w.mu.Lock()
	delete(w.arch.quiesced, d.ID)
	delete(w.arch.quiet, h)
	w.mu.Unlock()
	if w.streamer == nil || w.activateSeed == nil || !shouldAutoSeed(d, w.matchesSeed) {
		return
	}
	w.pinKeptSeed(d, h)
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
	if w.liveRowCheck == nil {
		return false
	}
	other, err := w.liveRowCheck(w.readCtx(), d.InfoHash, d.ID)
	if err != nil {
		log.Printf("downloads: #%d: check other rows: %v", d.ID, err)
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
