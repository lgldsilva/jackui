package handlers

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"io/fs"
	"log"
	"os"
	"path/filepath"

	"github.com/lgldsilva/jackui/internal/downloads"
	"github.com/lgldsilva/jackui/internal/handlers/httpshared"
	lh "github.com/lgldsilva/jackui/internal/handlers/local"
	"github.com/lgldsilva/jackui/internal/streamer"
	"github.com/lgldsilva/jackui/internal/transfer"
)

// ReconcilePendingTransfers re-submits transfers (promote/move) that a restart
// interrupted. The intent was persisted before the copy started (see
// submitPromotePlans); here we re-run whatever is still pending. The copy is
// resume-aware (copyFileAndRemove skips files already at the destination), so a
// re-submit only finishes the leftover — it never re-copies what completed.
//
// Called once at boot, AFTER the streamer/downloads stores are up. Each transfer
// goes back through the same transfer pool (bounded concurrency), so a big
// backlog won't thrash the disk.
func ReconcilePendingTransfers(r TransferResume) {
	pending, store := r.Pending, r.Downloads
	if pending == nil {
		return
	}
	list, err := pending.List(pendingCtx())
	if err != nil {
		log.Printf("transfer reconcile: list failed: %v", err)
		return
	}
	if len(list) == 0 {
		return
	}
	log.Printf("transfer reconcile: %d pending transfer(s) to resume after restart", len(list))
	for _, pt := range list {
		switch pt.Kind {
		case "promote":
			// A move that already left its source only needs recording; a copy
			// still to be made is asked about first.
			if !settlePromote(pending, store, pt) {
				r.resumePromote(pt)
			}
		default:
			// Unknown kind (older row / not yet supported): drop it so it doesn't
			// linger forever. The source file stays intact (nothing was deleted).
			log.Printf("transfer reconcile: dropping unsupported kind %q (#%d)", httpshared.SanitizeForLog(pt.Kind), pt.ID)
			pending.Forget(pendingCtx(), pt.ID)
		}
	}
}

// TransferResume is what resuming interrupted transfers needs.
type TransferResume struct {
	Pending   *transfer.Store
	Tracker   *transfer.Tracker
	Downloads *downloads.Store
	Streamer  *streamer.Streamer
	// Allowed re-asks whether the account that started a transfer may still
	// run it: the request that was checked is long gone. nil allows everything
	// (authentication off); an error means "could not tell".
	Allowed func(ctx context.Context, userID int) (bool, error)
	// HiddenNow is PromoteDeps.HiddenNow.
	HiddenNow func(ctx context.Context, userID int) (hiddenDownloadFilter, error)
	// Bases are the destination roots there are now, for the entries that did not
	// record theirs; nil leaves those unchecked.
	Bases []httpshared.PromoteDest
}

var errPromoteNoBase = errors.New("its destination is in no configured folder")

// baseOf is the root an entry's destination has to stay in: the recorded one, or
// the closest configured one that holds it.
func (r TransferResume) baseOf(pt transfer.Pending) (string, error) {
	base := decodePromote(pt).Base
	if base != "" || r.Bases == nil {
		return base, nil
	}
	for _, d := range r.Bases {
		root := filepath.Clean(d.Path)
		rel, err := filepath.Rel(root, pt.Dst)
		if d.Path != "" && err == nil && filepath.IsLocal(rel) && len(root) > len(base) {
			base = root
		}
	}
	if base == "" {
		return "", errPromoteNoBase
	}
	return base, nil
}

// permitted reports whether a pending promote may go on. A refused or
// unanswered one is left as it is — nothing is copied and nothing is deleted —
// and asked about again on the next start.
func (r TransferResume) permitted(pt transfer.Pending) bool {
	if r.Allowed == nil {
		return true
	}
	var pl promotePayload
	_ = json.Unmarshal([]byte(pt.Payload), &pl)
	ok, err := r.Allowed(pendingCtx(), pl.UserID)
	switch {
	case err != nil:
		log.Printf("transfer reconcile: promote #%d kept pending, permission unknown: %v", pl.DownloadID, err)
	case !ok:
		log.Printf("transfer reconcile: promote #%d kept pending, its account may no longer promote", pl.DownloadID)
	}
	return err == nil && ok
}

// missing reports whether path is known not to exist. An error means the
// filesystem did not answer: nothing may be concluded from it.
var missing = func(path string) (bool, error) {
	_, err := os.Stat(path)
	if errors.Is(err, fs.ErrNotExist) {
		return true, nil
	}
	return false, err
}

// settlePromote handles a promote with nothing left to copy. A source that is
// gone means the copy finished (the destination exists, so the download row is
// re-pointed at it) or the file was lost: either way the pending entry is
// cleared. It reports false only when the source is still there to be copied.
// A path that cannot be read, or a row that cannot be updated, keeps the entry
// for the next start.
func settlePromote(pending *transfer.Store, store *downloads.Store, pt transfer.Pending) bool {
	gone, err := missing(pt.Src)
	if err == nil && !gone {
		return false
	}
	if err == nil && diskAway(store, pt) {
		log.Printf("transfer reconcile: pending entry #%d kept: neither source nor destination is there (is the disk mounted?)", pt.ID)
		return true
	}
	if err == nil {
		err = recordPromote(store, pt)
	}
	if err != nil {
		log.Printf("transfer reconcile: pending entry #%d kept for the next start: %v", pt.ID, err)
		return true
	}
	pending.Forget(pendingCtx(), pt.ID)
	return true
}

// diskAway: with the source gone, a destination that is not there either means
// the move did not finish, which is what an unmounted disk looks like. The entry
// waits for it, unless the download itself was removed.
func diskAway(store *downloads.Store, pt transfer.Pending) bool {
	if gone, err := missing(pt.Dst); err != nil || !gone {
		return false // recordPromote judges what can be read
	}
	pl := decodePromote(pt)
	if pl.DownloadID <= 0 {
		return false
	}
	d, err := store.Get(pendingCtx(), pl.UserID, pl.DownloadID)
	removed := errors.Is(err, sql.ErrNoRows) || err == nil && d == nil
	return !removed
}

// recordPromote points the download row at the destination of a move that had
// already finished. A move that never started or was refused its destination, or
// a destination that does not exist, records nothing.
func recordPromote(store *downloads.Store, pt transfer.Pending) error {
	pl := decodePromote(pt)
	if pl.DownloadID <= 0 || pl.Queued || pl.Refused {
		return nil
	}
	gone, err := missing(pt.Dst)
	if err != nil || gone {
		return err
	}
	if placed, err := pl.placed(pt.Src, pt.Dst); err != nil {
		return err
	} else if !placed {
		if _, err := promoteOwner(store, pt); errors.Is(err, errPromoteStale) {
			return nil
		}
		return errPromoteNotPlaced
	}
	err = store.SetPromotedPath(pendingCtx(), downloads.Download{ID: pl.DownloadID, UserID: pl.UserID, FilePath: pt.Src}, pt.Dst)
	if errors.Is(err, sql.ErrNoRows) {
		return nil
	} // removed, already recorded, or moved elsewhere
	return err
}

// resumePromote resumes the entry if its account still may. It owns what is at
// the destination only if a copy had started; a destination that cannot be read
// waits for the next start. Files of another download are never touched: the
// entry is dropped, as nothing could ever finish it.
func (r TransferResume) resumePromote(pt transfer.Pending) {
	if _, err := promoteOwner(r.Downloads, pt); errors.Is(err, errPromoteStale) {
		log.Printf("transfer reconcile: pending entry #%d dropped: %v", pt.ID, err)
		r.Pending.Forget(pendingCtx(), pt.ID)
		return
	}
	free, err := vacant(pt.Dst)
	if err != nil {
		log.Printf("transfer reconcile: pending entry #%d kept for the next start: %v", pt.ID, err)
		return
	}
	owns := false
	if !free {
		if owns, err = decodePromote(pt).ownsDestination(pt.Src, pt.Dst); err != nil {
			log.Printf("transfer reconcile: pending entry #%d kept for the next start: %v", pt.ID, err)
			return
		}
	}
	if r.permitted(pt) {
		r.reconcilePromote(pt, owns)
	}
}

// reconcilePromote finishes a promote whose copy was cut off by a restart.
// resume: the destination holds what that copy had already written.
func (r TransferResume) reconcilePromote(pt transfer.Pending, resume bool) {
	pending, tr, store, s := r.Pending, r.Tracker, r.Downloads, r.Streamer
	pl := decodePromote(pt)

	info, statErr := os.Lstat(pt.Src)
	if statErr != nil {
		return // changed since settlePromote looked: the next start decides
	}

	// Old entries have no source ID. Never adopt a replacement as the
	// reference file for a new entry, even if the row has not changed.
	if info.Mode()&os.ModeSymlink != 0 || pl.SourceID != "" && pl.SourceID != promoteSourceID(info) {
		log.Printf("transfer reconcile: pending entry #%d kept: source changed", pt.ID)
		return
	}
	d, err := promoteOwner(store, pt)
	if err != nil {
		log.Printf("transfer reconcile: pending entry #%d kept for the next start: %v", pt.ID, err)
		return
	}
	base, err := r.baseOf(pt)
	if err != nil {
		log.Printf("transfer reconcile: pending entry #%d kept for the next start: %v", pt.ID, err)
		return
	}
	o := &promoteOpts{allowed: r.Allowed, hiddenNow: r.HiddenNow, revealed: pl.Revealed, store: store, s: s, sharedDir: base, userID: pl.UserID, keepSeeding: pl.KeepSeeding, tracker: tr, pending: pending}
	dst, err := o.staysInside(pt.Dst)
	if err != nil {
		log.Printf("transfer reconcile: pending entry #%d kept for the next start: %v", pt.ID, err)
		return
	}
	if resume && dst != pt.Dst {
		if resume, err = pl.ownsDestination(pt.Src, dst); err != nil {
			log.Printf("transfer reconcile: pending entry #%d kept for the next start: %v", pt.ID, err)
			return
		}
	}
	// Guarantees the destination directory (in the normal flow ensureTargetDir
	// handles this in the preparation phase; here we re-submit the copy directly).
	// #nosec G301 -- media/cache dir; 0755 intentional so the media server can read it
	if err := os.MkdirAll(filepath.Dir(dst), 0o755); err != nil {
		log.Printf("transfer reconcile: mkdir dst for #%d failed: %v", pl.DownloadID, err)
		return
	}
	files, bytes := lh.CountTree(pt.Src)
	p := &promotePlan{d: d, src: pt.Src, dst: dst, srcInfo: info, files: files, bytes: bytes, pid: pt.ID, resume: resume}
	label := safeBaseName(pt.Src, d.Name)
	tr.SubmitFor(pl.UserID, label, "promote", files, bytes, func(job *transfer.Job) {
		// The queue may have been long.
		_, err := promoteOwner(store, pt)
		if err == nil {
			err = runPromotePlan(o, p, job)
		} else {
			err = unlessCanceled(p, job, err)
		}
		o.settleResumed(p, err)
		if err != nil {
			job.Fail(err)
			log.Printf("transfer reconcile: resume promote #%d failed: %v", pl.DownloadID, err)
			return
		}
		job.Done()
	}, pt.Src, pt.Dst)
}
