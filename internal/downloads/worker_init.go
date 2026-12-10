package downloads

import (
	"context"
	"errors"
	"fmt"
	"log"
	"strings"
	"time"

	"github.com/anacrolix/torrent"
	"github.com/anacrolix/torrent/metainfo"

	"github.com/lgldsilva/jackui/internal/streamer"
)

// Init: torrent bootstrap (initDownload/ensureActive/fallback) — extracted from worker.go.
// initDownload resolves the magnet, waits for metadata, marks the target file
// for full download, and (on success) promotes the row into `tracked`. Runs in
// its own goroutine so a slow swarm never blocks the tick loop. Transient
// failures are retried on later ticks up to maxInitRetries; a context cancel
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
		w.failOrRetry(ctx, d, loadTorrentFailure(err))
		return nil, "", false
	}
	t, ok := w.streamer.Client().Torrent(hash)
	if !ok {
		w.failOrRetry(ctx, d, "torrent gone after EnsureActive")
		return nil, "", false
	}
	// Block waiting for metadata so the file slice is populated. ctx already
	// carries the 90s deadline, so we lean on it instead of a second timer.
	select {
	case <-t.GotInfo():
	case <-ctx.Done():
		w.failOrRetry(ctx, d, "timeout waiting for metadata")
		return nil, "", false
	}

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
	delete(w.retries, d.ID)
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
		// DownloadAll sets piece priority to Normal across the whole torrent —
		// anacrolix schedules every file to completion. ONE queue row, ONE slot.
		t.DownloadAll()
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
	// ok=false makes the caller return without tracking; the row is already a
	// completed link, and the idle torrent (no piece wanted) is evicted normally.
	if w.tryLinkExisting(d, hash, fileIdx, f) {
		return nil, nil, false
	}
	if err := w.streamer.VerifyFile(ctx, hash, fileIdx); err != nil {
		log.Printf("downloads: verify file (structural error) for download %d: %v", d.ID, err)
	}
	// File.Download() sets piece priority to Normal across the file's piece
	// range — anacrolix then schedules a full download to completion. Claimed so
	// another row's priority reconcile can't cancel it before we are tracked.
	w.claimAndWant(ctx, d.ID, hash, f)
	return f, nil, true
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
			log.Printf("downloads: failed to set error status for download %d: %v", d.ID, err)
		}
		return -1, false
	}
	// Persist the resolved FileIndex so subsequent ticks don't re-pick.
	if d.FileIndex != fileIdx {
		if err := w.store.SetFileIndex(w.writeCtx(), d.UserID, d.ID, fileIdx); err != nil {
			log.Printf("downloads: failed to set file index for download %d: %v", d.ID, err)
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
	if err == nil {
		return hash, nil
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
	base := w.completionBaseDir(d)
	if base == "" {
		return w.streamer.EnsureActive(ctx, src)
	}
	// Encrypted destination: direct-to-destination through the at-rest adapter,
	// so every piece is sealed as it lands and the mount never holds plaintext,
	// not even mid-download. A torrent already open on the cache storage (a
	// stream) keeps it; its completion then seals from the cache instead
	// (cache-then-move), so both layouts converge on the same containers.
	enc, err := w.encryptedStorage(base)
	if err != nil {
		return metainfo.Hash{}, err
	}
	if enc == nil {
		// The sink and the storage come from the same resolver: a sink with no
		// storage means the wiring is inconsistent, and writing plaintext files
		// into what may be an encrypted mount is the one thing not to do.
		if sink, serr := w.encryptedSink(base); serr != nil || sink != nil {
			return metainfo.Hash{}, errors.Join(errEncryptedStorageMissing, serr)
		}
	}
	return w.streamer.EnsureActiveForDownload(ctx, src, streamer.DownloadStorageSpec{
		BaseDir:   base,
		Sanitize:  sanitizeFolderName,
		Encrypted: enc,
	})
}

// fallbackMagnet returns a bare info_hash magnet when src is an http(s) URL (an
// ephemeral indexer .torrent link) and a 40-hex info_hash is known. ok is false
// when no fallback applies — src is already a magnet, or the hash is missing.
func fallbackMagnet(src, infoHash string) (magnet string, ok bool) {
	if infoHash == "" {
		return "", false
	}
	low := strings.ToLower(strings.TrimSpace(src))
	if !strings.HasPrefix(low, "http://") && !strings.HasPrefix(low, "https://") {
		return "", false
	}
	return "magnet:?xt=urn:btih:" + infoHash, true
}
