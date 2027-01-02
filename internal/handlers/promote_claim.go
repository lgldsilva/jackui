package handlers

import (
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"sync"
	"syscall"

	"github.com/lgldsilva/jackui/internal/downloads"
	"github.com/lgldsilva/jackui/internal/handlers/httpshared"
	lh "github.com/lgldsilva/jackui/internal/handlers/local"
	lb "github.com/lgldsilva/jackui/internal/local"
	"github.com/lgldsilva/jackui/internal/transfer"
)

// errPromoteDestTaken: something else reached the destination before the copy
// started. The move would overwrite it, or delete the source believing it had
// already been copied.
var errPromoteDestTaken = errors.New("destination already exists")

// errPromoteNotRecorded: without its entry a move cut short could not be resumed,
// and nothing would tell that its files are needed.
var errPromoteNotRecorded = errors.New("the move could not be recorded, so nothing was moved; try again")

// errPromoteCanceled: the user canceled a move that had moved nothing.
var errPromoteCanceled = errors.New("promotion canceled")

// errPromoteStale: the download of an entry is gone, or its files are elsewhere.
var errPromoteStale = errors.New("the download is no longer at the source of this move")

// promoteOwner returns the download an entry is moving. The source path alone
// proves nothing: another download may have taken it since. A row changes only
// after the whole move, so one that still has files to move is at the source.
func promoteOwner(store *downloads.Store, pt transfer.Pending) (*downloads.Download, error) {
	pl := decodePromote(pt)
	d, err := store.Get(pendingCtx(), pl.UserID, pl.DownloadID)
	if errors.Is(err, sql.ErrNoRows) || err == nil && (d == nil || filepath.Clean(d.FilePath) != filepath.Clean(pt.Src)) {
		return nil, errPromoteStale
	}
	return d, err
}

// checkSource runs inside the job, after any queue wait and destination claim.
func (o *promoteOpts) checkSource(p *promotePlan) error {
	if o.store == nil {
		return nil
	}
	d, err := o.store.Get(pendingCtx(), o.userID, p.d.ID)
	if errors.Is(err, sql.ErrNoRows) {
		return errPromoteStale
	}
	if err != nil {
		return err
	}
	if d.FilePath != p.src || d.KeepSeeding || d.Linked || d.Status != p.d.Status {
		return errPromoteStale
	}
	return o.stillVisible(p, d)
}

// stillVisible judges the curtain again: something may have been hidden while the
// copy waited, and the destination is one other people see. A move already
// begun is finished: leaving it split would hide nothing.
func (o *promoteOpts) stillVisible(p *promotePlan, d *downloads.Download) error {
	if o.hiddenNow == nil || o.revealed || p.resume {
		return nil
	}
	hidden, err := o.hiddenNow(pendingCtx(), o.userID)
	switch {
	case err != nil:
		return err
	case hidden.widened && (hidden.hides(*d) || hidden.hidesBelow(p.src)):
		return errCurtainUnavailable // it cannot be told: the entry is kept
	case hidden.hides(*d):
		return errPromoteNotFound
	case hidden.hidesBelow(p.src):
		return errPromoteNotWhole
	}
	return nil
}

// canceledWhileQueued: this job touched nothing, but a resumed move may already
// be split between both sides. Its entry only goes when the destination is
// still vacant; otherwise the next start finishes it.
func canceledWhileQueued(p *promotePlan) error {
	if free, err := vacant(p.dst); p.resume && (err != nil || !free) {
		return errors.New("canceled; the files already moved are finished on the next start")
	}
	return errPromoteCanceled
}

// unlessCanceled is err, which stopped a move before it touched anything. When the
// user canceled meanwhile it is that: an error worth another try would keep the
// entry, and the next start would run what was canceled.
func unlessCanceled(p *promotePlan, job *transfer.Job, err error) error {
	if job.Canceled() {
		if canceled := canceledWhileQueued(p); errors.Is(canceled, errPromoteCanceled) {
			return canceled
		}
	}
	return err
}

// vacant reports that nothing is at a destination. An error means that cannot
// be told.
func vacant(path string) (bool, error) {
	gone, err := missing(path)
	if errors.Is(err, syscall.ENOTDIR) {
		return true, nil // a parent is a file: nothing can be there
	}
	return gone, err
}

func decodePromote(pt transfer.Pending) promotePayload {
	var pl promotePayload
	_ = json.Unmarshal([]byte(pt.Payload), &pl)
	return pl
}

// Keep the identity across a restart, including for partially moved folders.
func promoteSourceID(info os.FileInfo) string {
	if info != nil {
		if st, ok := info.Sys().(*syscall.Stat_t); ok {
			return fmt.Sprintf("%d:%d", st.Dev, st.Ino)
		}
	}
	return ""
}

func (o *promoteOpts) payload(p *promotePlan, queued bool) string {
	raw, _ := json.Marshal(promotePayload{SourceID: promoteSourceID(p.srcInfo), DownloadID: p.d.ID, UserID: o.userID, KeepSeeding: o.keepSeeding, Queued: queued, Staged: true, Published: p.published && !queued, Revealed: o.revealed, Base: o.sharedDir})
	return string(raw)
}

// errPromoteDestBusy: another move is writing that destination right now. The
// entry is kept and judged again on the next start.
var errPromoteDestBusy = errors.New("another move is writing the destination")

// promoteDestinations holds what is being written: the pool runs moves in
// parallel, and two to one name would overwrite each other (or share the same
// scratch file, one deleting its source while the other still writes).
var promoteDestinations sync.Map

// claimDestination applies the no-clobber rule at the moment the copy starts
// (the request checked it long ago, behind a queue), holds the destination
// until release and records that the entry now owns it. A persisted entry that
// cannot record that does not start.
func (o *promoteOpts) claimDestination(p *promotePlan) (func(), error) {
	key := filepath.Clean(p.dst)
	if _, busy := promoteDestinations.LoadOrStore(key, struct{}{}); busy {
		return nil, fmt.Errorf("%w: %s", errPromoteDestBusy, p.dst)
	}
	release := func() { promoteDestinations.Delete(key) }
	dst, err := o.staysInside(p.dst)
	if err == nil {
		p.dst = dst
		err = destinationUsable(p)
	}
	if err == nil && p.resume {
		free, errFree := vacant(p.dst)
		p.published, err = !free, errFree
	}
	if err == nil {
		if err = o.pending.SetPayload(pendingCtx(), p.pid, o.payload(p, false)); err != nil {
			err = fmt.Errorf("record the copy: %w", err)
		}
	}
	if err != nil {
		release()
		return nil, err
	}
	return release, nil
}

// staysInside: no link takes the destination out of the root that was chosen.
func (o *promoteOpts) staysInside(dst string) (string, error) {
	if o.sharedDir == "" {
		return dst, nil // only an entry resumed without TransferResume.Bases
	}
	return lb.StaysInside(dst, o.sharedDir)
}

// destinationUsable: a fresh move needs an empty destination, a resumed one
// must find nothing there that differs from its source.
func destinationUsable(p *promotePlan) error {
	if err := httpshared.CheckTarget(p.dst); err != nil {
		return err
	}
	check := func() (bool, error) { return vacant(p.dst) }
	if p.resume {
		check = func() (bool, error) { return lh.Resumable(p.src, p.dst) }
	}
	usable, err := check()
	if err != nil {
		return fmt.Errorf("destination cannot be read: %w", err)
	}
	if !usable {
		return fmt.Errorf("%w: %s", errPromoteDestTaken, p.dst)
	}
	return nil
}

// releaseDestination gives the destination up after a failed copy that left
// nothing there.
func (o *promoteOpts) releaseDestination(p *promotePlan) {
	if free, err := vacant(p.dst); err == nil && free {
		_ = o.pending.SetPayload(pendingCtx(), p.pid, o.payload(p, true))
	}
}

// settleResumed is dropSettled for an entry resumed after a restart. Refused its
// destination, a folder may still be split between both sides: it stays, so that what
// is left at the source is not taken for unused, marked as not owning what is
// at the destination.
func (o *promoteOpts) settleResumed(p *promotePlan, err error) {
	if !p.resume || !p.srcInfo.IsDir() || !errors.Is(err, errPromoteDestTaken) {
		o.dropSettled(p.pid, err)
		return
	}
	raw, _ := json.Marshal(promotePayload{SourceID: promoteSourceID(p.srcInfo), DownloadID: p.d.ID, UserID: o.userID, KeepSeeding: o.keepSeeding, Refused: true, Staged: true, Published: true, Revealed: o.revealed, Base: o.sharedDir})
	_ = o.pending.SetPayload(pendingCtx(), p.pid, string(raw))
}

// dropSettled removes the pending entry of a move that finished, or that can
// no longer happen.
func (o *promoteOpts) dropSettled(pid int64, err error) {
	if err == nil || slices.ContainsFunc([]error{errPromoteDestTaken, errPromoteCanceled, errPromoteStale, errPromoteNotFound, errPromoteNotWhole},
		func(final error) bool { return errors.Is(err, final) }) {
		o.pending.Forget(pendingCtx(), pid)
	}
}
