package downloads

import (
	"context"
	"errors"
	"fmt"
	"log"
	"time"

	"github.com/anacrolix/torrent"
	"github.com/anacrolix/torrent/metainfo"

	"github.com/lgldsilva/jackui/internal/streamer"
)

// Init: torrent bootstrap (initDownload/ensureActive/fallback) — extracted from worker.go.
// initDownload resolves the magnet, waits for metadata, marks the target file
// for full download, and (on success) promotes the row into `tracked`. Runs in
// its own goroutine so a slow swarm never blocks the tick loop. Transient
// failures are retried after a wait (worker_retry.go); a context cancel
// (download paused/cancelled, or worker stopping) silently aborts without
// touching the row's status.
func (w *Worker) initDownload(ctx context.Context, d Download) {
	defer w.doneWG.Done()
	gen := initGen(ctx)
	defer func() {
		w.mu.Lock()
		// Clear pending + any deletion tombstone now that THIS init has fully
		// exited: the resurrection window is closed (we either bailed or promoted
		// under the lock above), so an ID reused by a later Create starts clean.
		// Done here (always-run defer) so the tombstone never leaks when init
		// bails before the promotion guard (e.g. EnsureActive failed). Only the
		// current owner clears — see init_gen.go.
		w.releasePendingLocked(d.ID, gen)
		w.mu.Unlock()
	}()

	ctx, cancel := context.WithTimeout(ctx, 90*time.Second)
	defer cancel()

	td, name, ok := w.resolveAndTrackDownload(ctx, d)
	if !ok {
		return
	}
	// Snapshot of the bytes already complete. Without it, a user who clicks
	// Download while streaming sees 0% for the first 2-4s (between init finishing
	// and the first tick running UpdateProgress) — and reads it as "it restarted".
	// VerifyFile above already reconciled the piece state, so BytesCompleted here
	// reflects the reality on disk.
	initialBytes, totalBytes, _ := td.progress()
	if initialBytes > 0 {
		if err := w.store.UpdateProgress(w.writeCtx(), d.UserID, d.ID, initialBytes); err != nil {
			log.Printf("downloads: failed to update initial progress for download %d: %v", d.ID, err)
		}
	}
	log.Printf("downloads: started #%d %q (file %d, %d bytes, completed=%d)", d.ID, name, d.FileIndex, totalBytes, initialBytes)
}

// resolveAndTrackDownload resolves metadata, prepares the target file, and
// promotes the initialized download into the worker's tracked set.
func (w *Worker) resolveAndTrackDownload(ctx context.Context, d Download) (*trackedDL, string, bool) {
	// EffectiveMagnet is the active alternative source when rotation has switched
	// away from the original, otherwise the original magnet. A common failure is
	// an ephemeral indexer .torrent URL (Jackett /dl/...) that has since 404'd —
	// ensureActiveWithFallback recovers via a bare info_hash magnet.
	hash, err := w.ensureActiveWithFallback(ctx, &d)
	if err != nil {
		log.Printf("downloads: #%d load torrent: %q", d.ID, err.Error())
		w.failOrRetry(ctx, d, loadFailure(err))
		return nil, "", false
	}
	td, name, ok := w.trackActivated(ctx, d, hash)
	if !ok {
		w.releaseDeletedInit(hash, d)
	}
	return td, name, ok
}

// trackActivated finishes the init of a row whose torrent is loaded.
func (w *Worker) trackActivated(ctx context.Context, d Download, hash metainfo.Hash) (*trackedDL, string, bool) {
	w.attributePending(ctx, hash, d)
	t, ok := w.streamer.Client().Torrent(hash)
	if !ok {
		w.failOrRetry(ctx, d, unreachable("torrent gone after EnsureActive"))
		return nil, "", false
	}
	// Block waiting for metadata so the file slice is populated. ctx already
	// carries the 90s deadline, so we lean on it instead of a second timer.
	select {
	case <-t.GotInfo():
	case <-ctx.Done():
		w.failOrRetry(ctx, d, unreachable("timeout waiting for metadata"))
		return nil, "", false
	}

	if !w.checkResolvedTarget(ctx, d, t.Name()) {
		return nil, "", false
	}
	w.collapseSingleFile(&d, t)
	w.activateGoals([]Download{d}, t)
	f, whole, ok := w.initTarget(ctx, &d, hash, t)
	if !ok {
		return nil, "", false
	}

	name := t.Name()
	w.streamer.RegisterDownload(name)
	// Persist resolved torrent metadata. file_path STORES ABSOLUTE (dataDir + path
	// inside the torrent) — not relative. It used to keep only `f.Path()`
	// (relative, e.g. "Folder/file.mkv"); if the post-completion move failed
	// (cross-mount, container OOM mid-copy), file_path was invalid for any
	// consumer (Local browser, Promote, etc.). Absolute: if the move succeeds,
	// SetFilePath overwrites it with the destination; if it fails, the file can
	// still be found in the cache by path. Whole-torrent: the torrent root in the
	// cache and the aggregated size.
	filePath, fileSize := w.initFilePath(d, t, f, name)
	if err := w.store.UpdateMetadata(w.writeCtx(), d.UserID, d.ID, name, filePath, fileSize); err != nil {
		log.Printf("downloads: failed to update metadata for download %d: %v", d.ID, err)
	}
	// Freeze the destination dir now that the name is known — completionBaseDir's
	// inputs (category grouping, auto-promote) can change before completion, and a
	// drift there was what wedged in-flight rows in `moving` after category grouping
	// shipped. The finalize prefers this frozen value over recomputing.
	if dest := w.completionDest(d, name); dest != "" {
		if err := w.store.SetCompletionDest(w.writeCtx(), d.UserID, d.ID, dest); err != nil {
			log.Printf("downloads: failed to set completion_dest for download %d: %v", d.ID, err)
		}
	}

	now := time.Now()
	td := &trackedDL{
		id:             d.ID,
		userID:         d.UserID,
		infoHash:       d.InfoHash,
		hash:           hash,
		torrent:        t,
		file:           f,
		whole:          whole,
		name:           name,
		startedAt:      now,
		lastProgressAt: now,
	}
	td.lastProgressBytes, _, _ = td.progress()
	if !w.promoteOrAbort(ctx, d, td, name) {
		return nil, "", false
	}
	return td, name, true
}

// promoteOrAbort moves a freshly-initialized download into `tracked` UNLESS it
// was cancelled or deleted while init was resolving metadata. Returns false
// (without promoting) in two cases:
//
//   - `pending` no longer holds our entry: the tick loop or Remove() deleted it
//     and called cancel (paused/cancelled/preempted/deleted).
//   - `removed` holds a tombstone: Remove() deleted the row while we were
//     resolving metadata. Re-promoting here would RESURRECT a row the user just
//     deleted — the intermittent "Remove didn't remove" window this fix closes.
//
// On abort it undoes the eviction protection initDownload speculatively
// registered. The tombstone itself is cleared by initDownload's deferred
// cleanup once this goroutine exits.
func (w *Worker) promoteOrAbort(ctx context.Context, d Download, td *trackedDL, name string) bool {
	w.mu.Lock()
	stillPending := w.ownsPendingLocked(d.ID, initGen(ctx))
	_, tombstoned := w.removed[d.ID]
	if !stillPending || tombstoned {
		w.mu.Unlock()
		w.releaseProtection(name, td.hash, d.ID)
		return false
	}
	w.tracked[d.ID] = td
	w.retries.forget(d.ID)
	w.mu.Unlock()
	return true
}

// initTarget marks the row's download target as wanted in anacrolix and
// returns it: a single *torrent.File for per-file rows, or the torrent itself
// (as a wholeTarget) for FileIndexWholeTorrent rows. ok=false means the row was
// already flipped to failed (no files in torrent).
//
// Both paths hash-check pieces ON DISK BEFORE marking them wanted. Without it,
// if the previous shutdown was ungraceful (SIGKILL by Docker before
// graceful-shutdown was ready), the anacrolix bolt DB is stale — pieces exist on
// disk but anacrolix marks them incomplete and would re-request those bytes from
// the swarm. VerifyFile/VerifyTorrent hash every piece and mark the matching ones
// Complete (idempotent, deduped per process).
func (w *Worker) initTarget(ctx context.Context, d *Download, hash metainfo.Hash, t wholeTarget) (*torrent.File, wholeTarget, bool) {
	if d.IsWholeTorrent() {
		if err := w.streamer.VerifyTorrent(ctx, hash); err != nil {
			log.Printf("downloads: verify torrent (structural error) for download %d: %v", d.ID, err)
		}
		if !w.startWhole(ctx, *d, hash, t) {
			return nil, nil, false
		}
		return nil, t, true
	}
	files := t.Files()
	fileIdx, okResolved := w.resolveFileIndex(d, files)
	if !okResolved {
		return nil, nil, false
	}
	f := files[fileIdx]
	// Cross-torrent dedup (#23): if this exact file is already on disk from another
	// completed download, adopt it (link) instead of re-downloading from the swarm.
	// Stop without tracking if the row was linked or ceased to be active.
	if w.tryLinkExisting(d, hash, fileIdx, f) {
		return nil, nil, false
	}
	if err := w.streamer.VerifyFile(ctx, hash, fileIdx); err != nil {
		log.Printf("downloads: verify file (structural error) for download %d: %v", d.ID, err)
	}
	if !w.admitFiles(ctx, hash, []Download{*d}, files) {
		return nil, nil, false
	}
	// File.Download() sets piece priority to Normal across the file's piece
	// range — anacrolix then schedules a full download to completion. Claimed so
	// another row's priority reconcile can't cancel it before we are tracked.
	w.claimAndWant(ctx, d.ID, hash, f)
	return f, nil, true
}

const (
	errFileAlreadyListed = "this file is already in your downloads"
	errSetStatusLog      = "downloads: failed to set error status for download %d: %v"
)

// failTakenIndex ends an automatic row whose file another row already has,
// unless it was paused or sent back to the queue meanwhile. The boot may have
// protected its torrent by name, and nothing else would release that.
func (w *Worker) failTakenIndex(d *Download) {
	changed, err := w.store.failDownloading(w.writeCtx(), *d, errFileAlreadyListed)
	if err != nil {
		log.Printf(errSetStatusLog, d.ID, err)
		return
	}
	if changed && d.Name != "" {
		w.releaseProtection(d.Name, parseHash(d.InfoHash), d.ID)
	}
}

// resolveFileIndex resolves the target file index in a torrent. If index is out of bounds,
// it auto-picks the best file. Returns the resolved index and true on success.
func (w *Worker) resolveFileIndex(d *Download, files []*torrent.File) (int, bool) {
	fileIdx := d.FileIndex
	if fileIdx >= 0 && fileIdx < len(files) {
		return fileIdx, true
	}
	// Auto-pick: FileIndex == -1 means "pick the best file".
	// We prefer the largest video/media file, or fall back to the largest file overall.
	fileIdx = pickBestFile(files)
	if fileIdx < 0 {
		if err := w.store.SetError(w.writeCtx(), d.UserID, d.ID, "no files in torrent"); err != nil {
			log.Printf(errSetStatusLog, d.ID, err)
		}
		return -1, false
	}
	// Persist the resolved FileIndex so subsequent ticks don't re-pick.
	if d.FileIndex != fileIdx {
		if err := w.store.SetFileIndex(w.writeCtx(), d.UserID, d.ID, fileIdx); err != nil {
			log.Printf("downloads: failed to set file index for download %d: %v", d.ID, err)
			if isUniqueViolation(err) {
				// The owner already has this very file in another row. Keeping the
				// index only in memory made every later write miss the row, which
				// then started over for ever.
				w.failTakenIndex(d)
				return -1, false
			}
		}
		d.FileIndex = fileIdx
	}
	return fileIdx, true
}

// ensureActiveWithFallback loads the torrent for a download, recovering from a
// dead primary source. Indexer .torrent links (Jackett /dl/...) are ephemeral —
// once the token/cache expires they 404, and a row whose stored "magnet" is
// actually such a URL would fail init forever. When that happens and the
// info_hash is known, we retry with a bare magnet (DHT + the streamer's injected
// public trackers resolve it) and persist it so later retries/reboots skip the
// dead URL.
func (w *Worker) ensureActiveWithFallback(ctx context.Context, d *Download) (metainfo.Hash, error) {
	src := d.EffectiveMagnet()
	hash, err := w.ensureActive(ctx, *d, src)
	if err == nil || errors.Is(err, errDestinationDenied) {
		return hash, err
	}
	alt, ok := fallbackMagnet(src, d.InfoHash)
	if !ok {
		return hash, err
	}
	log.Printf("downloads: #%d source failed (%v) — retrying via info_hash magnet", d.ID, err)
	h2, err2 := w.ensureActive(ctx, *d, alt)
	if err2 != nil {
		return hash, fmt.Errorf("%w; info_hash fallback also failed: %w", err, err2)
	}
	if uerr := w.store.SetActiveMagnet(w.writeCtx(), d.UserID, d.ID, alt); uerr != nil {
		log.Printf("downloads: #%d persist fallback magnet failed: %v", d.ID, uerr)
	} else {
		d.ActiveMagnet = alt
	}
	return h2, nil
}

// ensureActive adds the torrent, writing its data DIRECTLY to the configured
// bulk destination (download-to-bulk) when one is set — so torrents larger than
// the SSD cache don't overflow it and the move-on-completion is a no-op. With no
// destination configured it falls back to the cache (legacy streaming storage).
// The BaseDir is the destination PARENT (without the torrent-name segment); the
// storage appends <sanitizeFolderName(name)> itself once metadata resolves the
// real name — keeping the write path identical to completionDest.
func (w *Worker) ensureActive(ctx context.Context, d Download, src string) (metainfo.Hash, error) {
	base, permitted := w.authorizedBase(ctx, d)
	if !permitted {
		return metainfo.Hash{}, errDestinationDenied
	}
	if base == "" {
		return w.streamer.EnsureActive(ctx, src)
	}
	return w.streamer.EnsureActiveForDownload(ctx, src, streamer.DownloadStorageSpec{
		BaseDir:  base,
		Sanitize: sanitizeFolderName,
	})
}
