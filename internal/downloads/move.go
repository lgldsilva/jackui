package downloads

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/anacrolix/torrent/metainfo"

	"github.com/lgldsilva/jackui/internal/diskutil"
	"github.com/lgldsilva/jackui/internal/metrics/events"
	"github.com/lgldsilva/jackui/internal/parser"
	"github.com/lgldsilva/jackui/internal/renamer"
	"github.com/lgldsilva/jackui/internal/transfer"
)

// moveMaxAttempts bounds in-process retries of a post-download move before the
// row is marked `failed`. Without a bound a recurring error (e.g. the
// `permission denied` we saw on the destination) would retry forever, leaving the
// download wedged at "100% downloading". A move interrupted by app shutdown is
// NOT a failure: the row stays `moving` and boot rescue re-dispatches it.
const moveMaxAttempts = 3

// errMoveShutdown reports that the retry loop was cut short by app shutdown
// rather than giving up: the caller must leave the row `moving` (boot rescue
// skips `failed` rows, so marking it failed would strand the move).
var errMoveShutdown = errors.New("completion move interrupted by shutdown")

// errTransferCanceled ends the retries at once: the user stopped the move.
var errTransferCanceled = errors.New("transfer canceled")

// partialCopySuffix is the scratch extension the cross-filesystem copy writes
// before the atomic rename onto the final name (".partial" — distinct from the
// anacrolix storage's partSuffix ".part", which marks an unfinished DOWNLOAD).
// A crash mid-copy can therefore only ever leave a scratch file, never a
// truncated file at the final destination name.
const partialCopySuffix = ".partial"

// runCompletionMove performs the post-download relocation OFF the tick loop and
// finalizes the row. The move helpers are idempotent, so each retry resumes where
// the last left off. On success → `completed` (+ AI rename + ntfy); after
// moveMaxAttempts of a persistent error → `failed` with the message; on app
// shutdown mid-retry it returns leaving the row `moving` for boot rescue.
func (w *Worker) runCompletionMove(d Download, name string, relPaths []string, whole bool, total int64, job *transfer.Job) {
	// This goroutine owns the row's move for its whole lifetime: clear the
	// dispatch bookkeeping on every exit (success, failure, shutdown) so the
	// stuck-moving sweep can tell an owned row from a wedged one.
	defer w.clearMovingState(d.ID)
	dst, err := w.attemptCompletionMove(d, name, relPaths, whole, job)
	if errors.Is(err, errMoveShutdown) {
		// Not a failure: keep the row `moving` AND its eviction protection (the
		// data is still in the cache) so the boot-time rescue finishes the move.
		log.Printf("downloads: completion move #%d %q interrupted by shutdown; left moving for boot rescue", d.ID, name)
		return
	}
	if err != nil {
		w.endFailedMove(d, name, job, err)
		return
	}
	completed, err := w.store.FinishMove(w.writeCtx(), d.UserID, d.ID)
	if err != nil {
		log.Printf("downloads: failed to set status completed for download %d: %v", d.ID, err)
		job.Fail(err)
		return
	} else if !completed {
		if w.rowDeleted(d.ID) {
			w.abandonMove(d, name, job)
		} else {
			w.cancelTransfer(job)
			w.releaseProtection(name, parseHash(d.InfoHash), d.ID)
		}
		return
	}
	job.Done()
	log.Printf("downloads: completed #%d %q", d.ID, name)
	events.DownloadCompleted(events.DownloadKindSingle)
	body := fmt.Sprintf("%s · %.2f MB", name, float64(total)/1048576)
	go w.sendNtfy(context.Background(), "Download completed: "+name, body, "white_check_mark,torrent")
	// ORDER MATTERS: AI-rename BEFORE reseed. Both touch the same on-disk file —
	// the rename moves it, the reseed reopens the torrent on it. Running them
	// concurrently (the old `go ...; go ...`) raced: the reseed reopened the
	// torrent pointing at the cache/bulk path, then the rename moved the file out
	// from under it, leaving anacrolix holding an fd+mmap on the now-(deleted)
	// inode — the kernel can't reclaim those pages, so a single 2 GB file pinned
	// ~1.8 GB of RSS until the process dropped the torrent or restarted. Renaming
	// first (and persisting the new path via SetFilePath) lets the reseed's
	// relocatedStorage resolve the FINAL location. Runs inline: runCompletionMove
	// is already off the tick loop, in its own goroutine.
	if w.rowDeleted(d.ID) {
		w.dropDeletedTorrent(d)
		return
	}
	renamed := false
	// AI auto-rename (Plex-style) when configured. Whole-torrent rows skip it:
	// the rename chain targets ONE video file, not a tree of N files, and its
	// Movies/Series layout means nothing for a disc image or a music track.
	if w.aiClient != nil && dst != "" && !whole && renamable(d) && parser.IsVideoFile(dst) {
		if nd := w.aiRenameCompleted(d, dst); nd != "" {
			d.FilePath = nd
			renamed = true
		}
	}
	// Seed-tracker content keeps seeding from its NEW (bulk/renamed) home instead
	// of going idle: the download torrent still points at the now-moved cache file,
	// so we swap it onto the relocated storage. Status is `completed` + file_path
	// updated by now, so EnsureActive's relocatedStorage resolves to the real file.
	// For non-seed downloads that were renamed, reseedAfterCompletion still drops
	// the torrent so the stale handle on the moved file is released.
	if w.rowDeleted(d.ID) { // the AI call can take half a minute, renaming or not
		w.dropDeletedTorrent(d)
		return
	}
	w.reseedAfterCompletion(d, renamed)
}

// endFailedMove settles a move that gave up or was canceled: silently when the
// row was deleted, as `failed` otherwise.
func (w *Worker) endFailedMove(d Download, name string, job *transfer.Job, err error) {
	if w.rowDeleted(d.ID) {
		w.abandonMove(d, name, job)
		return
	}
	// The move gave up: release the eviction protection this move was
	// holding (checkCompletion dropped the tracked entry WITHOUT
	// unregistering precisely so the copy survives eviction). Without this
	// the name stays protected until the next restart — user Remove can't
	// release it either, because nothing tracks it anymore. Sibling-aware:
	// a still-tracked row of the same torrent keeps its protection.
	w.releaseProtection(name, parseHash(d.InfoHash), d.ID)
	if e := w.store.SetError(w.writeCtx(), d.UserID, d.ID, "move failed: "+err.Error()); e != nil {
		log.Printf("downloads: failed to mark move-failed #%d: %v", d.ID, e)
	}
	job.Fail(err)
	log.Printf("downloads: completion move #%d %q failed after %d attempts: %v", d.ID, name, moveMaxAttempts, err)
	events.DownloadMoveFailed(events.DownloadKindSingle)
}

// reseedAfterCompletion finalizes the torrent client handle after a download
// completes (bulk finalize, cache→dest move, or AI-rename):
//
//   - Seed-tracker content: Drop + EnsureActive so anacrolix re-attaches to the
//     bulk path and keeps seeding (no re-download).
//   - Everyone else: Drop the torrent always. Leaving it open mmaps the finished
//     file (4K bulk can pin 1+ GiB RSS per torrent). Previously we only dropped
//     when `renamed` was true, so download-to-bulk ("already in bulk", no rename)
//     kept the handle forever — and LiveStats polls on /api/downloads refreshed
//     lastAccess so idle GC never cleaned them up either.
//
// `renamed` is kept for call-site compatibility; drop no longer depends on it.
func (w *Worker) reseedAfterCompletion(d Download, renamed bool) {
	_ = renamed
	if d.InfoHash == "" {
		return
	}
	var h metainfo.Hash
	if err := h.FromHexString(d.InfoHash); err != nil {
		return
	}
	if w.hashInUse(h, d.ID) {
		// Another row (e.g. another user's download of the same torrent) is still
		// downloading it: dropping or re-adding the shared handle would kill it.
		log.Printf("downloads: #%d %q complete; torrent still in use by another row — not dropped/reseeded", d.ID, d.Name)
		return
	}
	if w.archivedMeanwhile(d.ID) {
		// Archived while its move ran: the row is inactive, so it must not
		// start seeding now — nor on the next boot, so the persisted auto-seed
		// goes too (DropSeed). Unarchive re-activates it.
		w.dropTorrentSeed(h)
		log.Printf("downloads: #%d %q complete while archived — not reseeded", d.ID, d.Name)
		return
	}
	w.pinKeptSeed(d, h) // a seed_after row keeps seeding like a seed-tracker torrent
	if w.matchesSeed == nil || !w.matchesSeed(h) {
		// Public/indexer swarms: stop seeding and release mmap/RSS.
		w.dropTorrent(h)
		log.Printf("downloads: #%d %q dropped after complete (not a seed-tracker)", d.ID, d.Name)
		return
	}
	w.streamer.Drop(h)
	ctx, cancel := context.WithTimeout(context.Background(), 90*time.Second)
	defer cancel()
	err := w.activateSeed(ctx, d.SeedSource())
	if w.rowDeleted(d.ID) {
		// Deleted meanwhile: Remove found nothing loaded to drop, and the
		// activation persisted the seed again.
		w.dropDeletedTorrent(d)
		return
	}
	if err != nil {
		log.Printf("downloads: reseed #%d %q failed: %v", d.ID, d.Name, err)
		return
	}
	log.Printf("downloads: #%d %q reseeding from bulk (seed-tracker)", d.ID, d.Name)
}

// attemptCompletionMove runs the move with bounded retries, reporting progress to
// job. It returns the destination path on success, or the last error after
// moveMaxAttempts. A shutdown signal (w.stop) aborts the retry loop early with
// errMoveShutdown so the caller leaves the row `moving` for boot rescue.
func (w *Worker) attemptCompletionMove(d Download, name string, relPaths []string, whole bool, job *transfer.Job) (string, error) {
	run := completionRun{d: d, name: name, relPaths: relPaths, whole: whole, job: job, inPlace: true}
	var err error
	for attempt := 1; attempt <= moveMaxAttempts; attempt++ {
		var dst string
		dst, err = w.completionAttempt(&run)
		if err == nil || errors.Is(err, errTransferCanceled) {
			return dst, err
		}
		log.Printf("downloads: completion move #%d %q attempt %d/%d: %v", d.ID, name, attempt, moveMaxAttempts, err)
		if attempt == moveMaxAttempts {
			break
		}
		select {
		case <-w.stop:
			return "", errMoveShutdown
		case <-job.Context().Done(): // canceled: the next attempt ends at once
		case <-time.After(time.Duration(attempt) * w.moveBackoff):
		}
	}
	return "", err
}

// completionRun carries one finished download through its retried attempts.
type completionRun struct {
	d        Download
	name     string
	relPaths []string
	whole    bool
	job      *transfer.Job
	// inPlace: whether the data already sits at its destination is still an
	// open question. The first probe that finds nothing there settles it —
	// once a move has started, a half-filled destination would pass for a
	// finished download.
	inPlace bool
}

// completionAttempt is one try at leaving a finished download where it belongs.
// Download-to-bulk: when the data was written STRAIGHT to its final
// destination, there's nothing to move — finalize in place. Covers the
// selected-file-in-multi case too (the storage preserves the internal tree,
// which moveDownloadedFile would flatten). The move runs when the data ISN'T at
// the bulk path (no destination configured, or a legacy cache download).
func (w *Worker) completionAttempt(r *completionRun) (string, error) {
	if r.inPlace {
		dst, ok, refused := w.tryFinalizeBulk(r.d, r.name, r.relPaths, r.whole)
		switch {
		case ok:
			return dst, nil // nothing moved, so nothing a cancel could stop
		case refused && !r.job.Canceled():
			// The data sits where this user may not write right now, so this
			// attempt moves nothing. Retried like any move error: a refusal may
			// be a database blip.
			return "", errDestinationDenied
		}
		r.inPlace = false
	}
	if r.job.Canceled() {
		return "", errTransferCanceled
	}
	switch {
	case !w.resolvedAllowed(w.readCtx(), r.d, r.name):
		return "", errDestinationDenied
	case r.whole:
		return w.moveCompletedTorrentFiles(r.d, r.name, r.relPaths, r.job)
	}
	return w.moveCompletedFile(r.d, r.relPaths[0], r.name, r.job)
}

// tryFinalizeBulk finalizes a download whose data was written DIRECTLY to its
// bulk destination (download-to-bulk): no move, just persist file_path and
// release the eviction guard. Returns ok=false (so the caller falls back to the
// cache→dest move) when no destination is configured OR the data isn't actually
// at the expected bulk path — e.g. a legacy download that landed in the cache
// before this change. dst is the file (or torrent dir) path on ok. refused
// reports data found only where this user may not write right now.
func (w *Worker) tryFinalizeBulk(d Download, name string, relPaths []string, whole bool) (dst string, ok, refused bool) {
	if w.completionBaseDir(d) == "" {
		return "", false, false
	}
	// Probe each candidate destination dir (frozen → current → category-less) and
	// finalize at the first one that actually holds the data. The fallbacks cover
	// rows whose storage wrote BEFORE category grouping shipped: the current
	// completionDest points at .../<category>/<torrent> (empty), so without the
	// category-less probe they wedged with "completed file not found".
	for _, destDir := range w.bulkDestCandidates(d, name) {
		dst := destDir
		if whole {
			if !holdsTree(destDir, name, relPaths) {
				continue
			}
		} else {
			dst = filepath.Join(destDir, bulkRelPath(name, relPaths[0]))
			if !fileExists(dst) {
				continue
			}
		}
		// A frozen or legacy candidate is not derived from today's settings, so
		// each one is judged as the exact directory it is — and only once the
		// data is known to be there, so a row with nothing in bulk never waits
		// on the policy.
		if !w.pathAllowed(w.readCtx(), d, destDir) {
			refused = true
			continue
		}
		if err := w.store.SetFilePath(w.writeCtx(), d.UserID, d.ID, dst); err != nil {
			log.Printf(logFmtSetFilePathFailed, d.ID, err)
		}
		w.releaseProtection(name, parseHash(d.InfoHash), d.ID)
		log.Printf("downloads: #%d %q already in bulk (no move) → %s", d.ID, name, dst)
		return dst, true, false
	}
	return "", false, refused
}

// holdsTree: every file of the torrent sits at its final name under dir. Part
// of them (a move cut by a restart, leftover .part files) is not a finished
// download: the move completes it.
func holdsTree(dir, torrentName string, relPaths []string) bool {
	found := false
	for _, rel := range relPaths {
		if isPadPath(torrentName, rel) {
			continue
		}
		dst, err := wholeTorrentDest(dir, torrentName, rel)
		if err != nil || !fileExists(dst) {
			return false
		}
		found = true
	}
	return found
}

// bulkDestCandidates lists the per-torrent destination dirs to probe when
// finalizing a download-to-bulk row, in priority order:
//  1. the dir FROZEN at metadata-resolve (authoritative — no drift),
//  2. the freshly-computed completionDest (current category/auto-promote),
//  3. a category-LESS variant (covers rows whose storage wrote before category
//     grouping was added — the move-not-found wedge).
//
// Deduped, empties dropped. The category-less entry only appears when category
// grouping is actually in effect (the base ends with the category segment).
func (w *Worker) bulkDestCandidates(d Download, name string) []string {
	var out []string
	add := func(dir string) {
		if dir == "" {
			return
		}
		for _, x := range out {
			if x == dir {
				return
			}
		}
		out = append(out, dir)
	}
	add(d.CompletionDest)
	add(w.completionDest(d, name))
	if base := w.completionBaseDir(d); base != "" {
		if cat := categoryFolder(d.Category); cat != "" && filepath.Base(base) == cat {
			add(filepath.Join(filepath.Dir(base), sanitizeFolderName(name)))
		}
	}
	return out
}

// bulkRelPath mirrors bulkRel for a torrent-relative path string: strips the
// torrent-name root so it matches the download storage layout.
func bulkRelPath(name, rel string) string {
	return filepath.FromSlash(strings.TrimPrefix(rel, name+"/"))
}

// moveDownloadedFile moves the completed file (final or leftover .part) for
// relPath from dataDir into destDir, returning the destination path. The dst
// always uses the final name, never .part. onBytes (nil-safe) receives the bytes
// copied so the caller can report transfer progress.
func moveDownloadedFile(ctx context.Context, dataDir, destDir, relPath string, onBytes func(int64)) (string, error) {
	dst := filepath.Join(destDir, filepath.Base(relPath))
	src := resolveCompletedSrc(dataDir, relPath)
	if src == "" {
		// Source isn't in the cache. If it's already at the destination, the move
		// was done on a previous attempt (or the file was downloaded straight to
		// bulk via relocated storage) — idempotent success, NOT an error. Mirrors
		// the whole-torrent path (moveTreeEntry); without it, a single-file
		// completed download whose file already lives in bulk wedged the row with
		// "move failed: completed file not found in /data/streams".
		if fileExists(dst) {
			return dst, nil
		}
		// anacrolix relocated storage writes dst+".part" while pieces land and
		// renames it on completion; a torrent dropped before that rename finishes
		// leaves a complete-size .part at the destination. Finishing the rename here
		// recovers the file without re-downloading anything.
		if part := dst + partSuffix; fileExists(part) {
			if err := os.Rename(part, dst); err == nil {
				return dst, nil
			}
		}
		return "", fmt.Errorf("completed file not found in %s for %q", dataDir, relPath)
	}
	// Destination already present: only trust it as "already moved" (drop the
	// cache copy, succeed) when its size matches the source. A mismatch is the
	// fingerprint of a copy truncated by a crash (the pre-atomic scheme wrote
	// straight to dst with O_TRUNC) — recopy instead of deleting the complete
	// source, or the row would end `completed` pointing at truncated media.
	if st, err := os.Stat(dst); err == nil {
		if srcSt, serr := os.Stat(src); serr == nil && st.Size() == srcSt.Size() {
			_ = os.Remove(src)
			return dst, nil
		}
		// Truncated/partial destination: fall through — the move below replaces
		// it atomically (rename/copy-then-rename), never leaving it truncated.
	}
	// #nosec G301 -- media/cache dir; 0755 intentional so the media server can read it
	if err := os.MkdirAll(destDir, 0o755); err != nil {
		return "", fmt.Errorf("mkdir %s: %w", destDir, err)
	}
	if err := moveFileProgress(ctx, src, dst, onBytes); err != nil {
		return "", fmt.Errorf("move %s → %s: %w", src, dst, err)
	}
	return dst, nil
}

// moveCompletedFile relocates a finished download from the streaming cache to the
// dedicated downloadDir (per-user, per-torrent folder). Takes the torrent-relative
// path + name as strings (not the *trackedDL) so it stays unit-testable. Returns
// an error (instead of failing silently) so the caller only flips the row to
// "completed" when the file actually reached its home — handling the case where
// the anacrolix storage left a complete ".part" that wasn't renamed yet.
func (w *Worker) moveCompletedFile(d Download, relPath, torrentName string, job *transfer.Job) (string, error) {
	destDir := w.completionDest(d, torrentName)
	if destDir == "" {
		return "", nil
	}
	dst, err := moveDownloadedFile(job.Context(), w.dataDir, destDir, relPath, job.AddBytesFunc())
	if err != nil {
		return "", err
	}
	job.FileDone()
	if err := w.store.SetFilePath(w.writeCtx(), d.UserID, d.ID, dst); err != nil {
		log.Printf(logFmtSetFilePathFailed, d.ID, err)
	}
	w.releaseProtection(torrentName, parseHash(d.InfoHash), d.ID)
	log.Printf("downloads: moved #%d %q → %s", d.ID, torrentName, dst)
	return dst, nil
}

// moveCompletedTorrent relocates EVERY file of a finished whole-torrent
// download from the streaming cache into downloadDir/<user>/<torrent>/,
// preserving the directory structure inside the torrent. Returns the torrent's
// destination directory (persisted as the row's file_path). Same contract as
// moveCompletedFile: an error means nothing was flipped to completed and the
// next tick retries — moveCompletedTree is idempotent, so a retry (or the
// boot-time orphan re-queue) skips files that already reached the destination.
func (w *Worker) moveCompletedTorrent(d Download, td *trackedDL) (string, error) {
	return w.moveCompletedTorrentFiles(d, td.name, wholeTorrentRelPaths(td.whole.Files()), nil)
}

// moveCompletedTorrentFiles is moveCompletedTorrent's core, taking the already-
// resolved torrent-relative paths (so it runs off the tick without the live
// torrent) and a transfer.Job for progress. Same idempotent/error contract.
func (w *Worker) moveCompletedTorrentFiles(d Download, torrentName string, relPaths []string, job *transfer.Job) (string, error) {
	destDir := w.completionDest(d, torrentName)
	if destDir == "" {
		return "", nil
	}
	if err := moveCompletedTree(job.Context(), w.dataDir, destDir, torrentName, relPaths, job.AddBytesFunc(), job.FileDone); err != nil {
		return "", err
	}
	if err := w.store.SetFilePath(w.writeCtx(), d.UserID, d.ID, destDir); err != nil {
		log.Printf(logFmtSetFilePathFailed, d.ID, err)
	}
	w.releaseProtection(torrentName, parseHash(d.InfoHash), d.ID)
	log.Printf("downloads: moved whole torrent #%d %q (%d files) → %s", d.ID, torrentName, len(relPaths), destDir)
	return destDir, nil
}

// moveCompletedTree moves every torrent-relative path from dataDir into
// destDir, keeping the structure inside the torrent. The leading
// "<torrentName>/" segment is stripped (destDir already carries the per-torrent
// folder). Idempotent: a file whose source is gone but whose destination exists
// was moved by a previous (interrupted) attempt and is skipped.
func moveCompletedTree(ctx context.Context, dataDir, destDir, torrentName string, relPaths []string, onBytes func(int64), onFileDone func()) error {
	for _, rel := range relPaths {
		if err := ctx.Err(); err != nil {
			return err // canceled via Tracker.Cancel — stop between files
		}
		moved, err := moveTreeEntry(ctx, dataDir, destDir, torrentName, rel, onBytes)
		if err != nil {
			return err
		}
		if moved && onFileDone != nil {
			onFileDone() // a relocated (or already-present) file counts toward X/Y
		}
	}
	return nil
}

// moveTreeEntry relocates one torrent-relative file into destDir. moved=true when
// a file was moved OR already sat at the destination (a prior attempt); moved=
// false for a skipped BEP 47 pad entry. Idempotent — safe to re-run after an
// interrupted move.
func moveTreeEntry(ctx context.Context, dataDir, destDir, torrentName, rel string, onBytes func(int64)) (bool, error) {
	if isPadPath(torrentName, rel) {
		return false, nil
	}
	dst, err := wholeTorrentDest(destDir, torrentName, rel)
	if err != nil {
		return false, err
	}
	src := resolveCompletedSrc(dataDir, rel)
	if src == "" {
		if fileExists(dst) {
			return true, nil // already moved on a previous attempt
		}
		// anacrolix relocated storage may have written dst+".part" and not yet
		// renamed it (torrent dropped mid-rename). Completing the rename here
		// recovers without re-downloading. Mirrors moveDownloadedFile.
		if part := dst + partSuffix; fileExists(part) {
			if err := os.Rename(part, dst); err == nil {
				return true, nil
			}
		}
		return false, fmt.Errorf("completed file not found in %s for %q", dataDir, rel)
	}
	// Destination already present: same contract as moveDownloadedFile — trust
	// it as "already moved" ONLY when the size matches the source (relocated
	// storage writing directly to bulk leaves matching sizes); a mismatch is a
	// truncated copy from a crash, which the move below replaces atomically.
	// Never delete the source over a size mismatch.
	if st, err := os.Stat(dst); err == nil {
		if srcSt, serr := os.Stat(src); serr == nil && st.Size() == srcSt.Size() {
			_ = os.Remove(src)
			return true, nil
		}
	}
	// #nosec G301 -- media/cache dir; 0755 intentional so the media server can read it
	if err := os.MkdirAll(filepath.Dir(dst), 0o755); err != nil {
		return false, fmt.Errorf("mkdir for %q: %w", rel, err)
	}
	if err := moveFileProgress(ctx, src, dst, onBytes); err != nil {
		return false, fmt.Errorf("move %s → %s: %w", src, dst, err)
	}
	return true, nil
}

// wholeTorrentDest resolves the destination path for one torrent-relative file,
// rejecting metadata-supplied paths that would escape destDir (".." traversal —
// torrent metadata is untrusted input).
func wholeTorrentDest(destDir, torrentName, rel string) (string, error) {
	if !filepath.IsLocal(filepath.FromSlash(rel)) {
		return "", fmt.Errorf("unsafe path %q in torrent", rel)
	}
	rel = strings.TrimPrefix(rel, torrentName+"/")
	// Re-validate AFTER the strip: "Name/../x" is lexically local as a whole
	// (it cleans to "x") but escapes destDir once the leading "Name/" is gone.
	if !filepath.IsLocal(filepath.FromSlash(rel)) {
		return "", fmt.Errorf("unsafe path %q in torrent", rel)
	}
	return filepath.Join(destDir, filepath.FromSlash(rel)), nil
}

// isPadPath reports whether a torrent-relative path is a BEP 47 padding entry
// by the ".pad/" naming convention (with or without the torrent's root folder
// prefix). Pad files exist only to piece-align the real content and may never
// be materialized on disk — trying to move one would fail every completion
// retry, wedging the download in `downloading` forever.
func isPadPath(torrentName, rel string) bool {
	rel = strings.TrimPrefix(rel, torrentName+"/")
	return strings.HasPrefix(rel, ".pad/")
}

// renamable: the rename moves a file under downloadDir/<user>, so it is only for
// downloads that landed there by default. An *arr import keeps the name and the
// tree the *arr asked for, and a picked destination stays picked.
func renamable(d Download) bool { return d.Source != SourceArr && d.DestBase == "" }

// aiRenameCompleted re-organizes a completed download into a Plex-style path
// under downloadDir, using the AI+TMDB rename chain — the same one the promote
// flow uses. Runs off the tick loop and is best-effort: any failure leaves the
// file where moveCompletedFile already put it. Only invoked when an AI client is
// configured ("if the AI is available"). Returns the new path on success, or
// "" when nothing was moved (no-op preview, error, or destination == source), so
// the caller knows whether the file was relocated and a stale torrent handle on
// the old path must be released.
func (w *Worker) aiRenameCompleted(d Download, currentPath string) string {
	base := w.userRoot(d.UserID)
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	preview, err := renamer.GeneratePreview(ctx, w.aiClient, w.tmdbClient, filepath.Base(currentPath))
	if err != nil || preview == nil || preview.TargetPath == "" {
		return ""
	}
	targetRel := renamer.ResolveTargetConflict(base, preview.TargetPath)
	newDst := filepath.Join(base, targetRel)
	if newDst == currentPath {
		return ""
	}
	// The rename leaves the destination the completion was checked for.
	if !w.pathAllowed(w.readCtx(), d, newDst) {
		return ""
	}
	// #nosec G301 -- media/cache dir; 0755 intentional so the media server can read it
	if err := os.MkdirAll(filepath.Dir(newDst), 0o755); err != nil {
		log.Printf("downloads: AI-rename mkdir #%d: %v", d.ID, err)
		return ""
	}
	var size int64
	if st, e := os.Stat(currentPath); e == nil {
		size = st.Size()
	}
	job := w.tracker.StartFor(d.UserID, filepath.Base(newDst), "ai-rename", 1, size)
	if err := moveFileProgress(job.Context(), currentPath, newDst, job.AddBytesFunc()); err != nil {
		job.Fail(err)
		log.Printf("downloads: AI-rename move #%d: %v", d.ID, err)
		return ""
	}
	job.FileDone()
	job.Done()
	if err := w.store.SetFilePath(w.writeCtx(), d.UserID, d.ID, newDst); err != nil {
		log.Printf("downloads: AI-rename set path #%d: %v", d.ID, err)
		return ""
	}
	// The per-torrent folder moveCompletedFile created is now empty — tidy it.
	_ = diskutil.RemoveEmptyDir(filepath.Dir(currentPath))
	log.Printf("downloads: AI-renamed #%d → %s", d.ID, newDst)
	return newDst
}

// moveFileWithFallback renames src→dst, falling back to copy+remove across
// filesystems (EXDEV). Mirrors the promote move semantics. Delegates to
// moveFileProgress (no progress reporting); aiRenameCompleted uses the metered
// form directly for the Transfers dock.
func moveFileWithFallback(src, dst string) error {
	return moveFileProgress(context.Background(), src, dst, nil)
}

// renameFn is os.Rename, overridable in tests to force the cross-filesystem copy
// fallback (EXDEV can't be reproduced within a single temp dir).
var renameFn = os.Rename

// moveFile moves src to dst with no progress reporting (see moveFileProgress).
func moveFile(src, dst string) error { return moveFileProgress(context.Background(), src, dst, nil) }

// moveFileProgress moves src to dst. Tries os.Rename first (cheap, same-
// filesystem; reports the file size as one chunk so a same-fs move still shows
// 100% on the progress bar); falls back to copy+delete for cross-filesystem moves
// (DataDir on one volume, DownloadDir on another), streaming through a
// transfer.ProgressReader so onBytes (nil-safe) sees the copy advance.
//
// The copy is ATOMIC: bytes land on dst+partialCopySuffix, the scratch file is
// fsynced and closed, and only then renamed onto dst — so a kill -9 mid-copy
// leaves (at worst) a scratch file, never a truncated dst that a later
// "dst exists ⇒ already done" check would pass off as the finished move. The
// source is removed only after the complete copy is durable at dst.
func moveFileProgress(ctx context.Context, src, dst string, onBytes func(int64)) error {
	if err := renameFn(src, dst); err == nil {
		if onBytes != nil {
			if st, e := os.Stat(dst); e == nil {
				onBytes(st.Size())
			}
		}
		return nil
	}
	// #nosec G304 -- path validated by Browser.ResolvePath (traversal/symlink guard) or derived from internal hash/config
	in, err := os.Open(src)
	if err != nil {
		return err
	}
	defer func() { _ = in.Close() }()
	// Write to the scratch name, never the final one: an interrupted copy must
	// not be observable (or mistaken for a finished move) at dst.
	partial := dst + partialCopySuffix
	// #nosec G304 G302 -- path validated by Browser.ResolvePath (traversal/symlink guard) or derived from internal hash/config; media file; 0644 intentional for readability
	out, err := os.OpenFile(partial, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0644)
	if err != nil {
		return err
	}
	// Cross-device copy streams through a ctx-aware reader so a Tracker.Cancel
	// aborts it mid-file (only the scratch file is affected; dst stays untouched).
	if _, err := io.Copy(out, transfer.ProgressReaderCtx(ctx, in, onBytes)); err != nil {
		_ = out.Close()
		_ = os.Remove(partial)
		return err
	}
	// Flush to disk BEFORE the rename: the whole point is that once dst exists
	// under its final name, every byte is durable — otherwise a crash after the
	// rename (and before the page cache flushed) would leave a truncated dst
	// while the source is gone.
	if err := out.Sync(); err != nil {
		_ = out.Close()
		_ = os.Remove(partial)
		return err
	}
	if err := out.Close(); err != nil {
		_ = os.Remove(partial)
		return err
	}
	// The scratch file lives in dst's directory, so this rename is always
	// same-filesystem — os.Rename directly (NOT renameFn, whose EXDEV stub
	// models the src↔dst device boundary only).
	if err := os.Rename(partial, dst); err != nil {
		_ = os.Remove(partial)
		return err
	}
	return os.Remove(src)
}
