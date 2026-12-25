package watchfolder

import (
	"context"
	"errors"
	"path"

	"github.com/lgldsilva/jackui/internal/dbutil"
	"github.com/lgldsilva/jackui/internal/downloads"
	"github.com/lgldsilva/jackui/internal/publicationintent"
	"github.com/lgldsilva/jackui/internal/publicationrequest"
)

// addLocal enqueues ONE whole-torrent row; the ledger outcome commits in
// the same transaction as the row, so a crash can never leave a row this
// drop added without its ledger record. An owner row of that torrent that
// already exists (any status, archived included) makes it a duplicate.
func (w *Worker) addLocal(ctx context.Context, owner int, j job, a Alias, it Item) (*outcome, error) {
	d := downloads.Download{UserID: owner, InfoHash: it.InfoHash, Name: it.Name, Magnet: it.Magnet,
		DestBase: a.Base, DestSubdir: path.Join(a.Subdir, j.route.Subdir())}
	if d.DestSubdir == "." {
		d.DestSubdir = ""
	}
	opt := downloads.WatchOptions{Paused: j.route.held(), SeedAfter: j.route.Seed}
	row, inserted, err := w.cfg.Downloads.EnqueueWatched(ctx, d, opt, func(ctx context.Context, tx *dbutil.Tx, r *downloads.Download) error {
		return w.cfg.Ledger.Finish(ctx, tx, j.token, StateAdded, "", int64(r.ID), 0)
	})
	if err != nil {
		return nil, err
	}
	if inserted {
		return &outcome{state: StateAdded, item: it, alias: a}, nil
	}
	var id int64
	if row != nil {
		id = int64(row.ID)
	}
	if err := w.cfg.Ledger.Finish(ctx, nil, j.token, StateDuplicate, "", id, 0); err != nil {
		return nil, err
	}
	return &outcome{state: StateDuplicate, item: it, alias: a}, nil
}

// driveRun is one Drive batch run: the ledger token it records under, the
// destination sub-folder, whether to keep seeding from Drive, and whether
// an earlier attempt of the same item already reached the backend.
type driveRun struct {
	token, subdir   string
	seed, wasCalled bool
}

// hold records a Drive drop under _paused/_review as held: nothing is
// published until the owner starts it from Downloads.
func (w *Worker) hold(ctx context.Context, j job, a Alias, it Item) (*outcome, error) {
	if err := w.cfg.Ledger.Hold(ctx, j.token, it.Magnet, j.route.hold(), j.route.Seed); err != nil {
		return nil, err
	}
	return &outcome{state: StateHeld, item: it, alias: a}, nil
}

// addDrive publishes every file of the torrent to the alias' destination.
// A run cut short (timeout, shutdown) or not done is infrastructure: the
// same token runs it again (idempotent) on a later scan. wasCalled says an
// earlier attempt of THIS item reached the backend, so intents found
// already there are its own work (added), not a duplicate.
func (w *Worker) addDrive(ctx context.Context, owner int, run driveRun, a Alias, it Item) (*outcome, error) {
	n, err := w.cfg.Ledger.MarkCalled(ctx, run.token)
	if err != nil {
		return nil, err
	}
	if n > maxDriveAttempts {
		// Never a stuck head of the Drive queue: a run that keeps failing
		// the same way is given up (the user can drop it again).
		return w.record(ctx, run.token, &outcome{state: StateFailed, reason: ReasonDriveGaveUp, item: it, alias: a})
	}
	dctx, cancel := context.WithTimeout(ctx, driveItemTimeout)
	defer cancel()
	req := publicationrequest.DirectBatchRequest{Magnet: it.Magnet, InfoHash: it.InfoHash, All: true,
		Account: a.Account, Logical: a.Logical, TargetNode: a.Node, Subdir: run.subdir}
	p, err := w.cfg.Drive(dctx, int64(owner), req, run.seed)
	if err != nil {
		r, ok := driveReason(err)
		if !ok || ctx.Err() != nil {
			return nil, err
		}
		return w.record(ctx, run.token, &outcome{state: StateFailed, reason: r, item: it, alias: a})
	}
	if p.Done < p.Total {
		return nil, errors.New("watchfolder: drive batch did not finish")
	}
	oc, err := driveOutcome(p, run.wasCalled, it, a)
	if err != nil {
		return nil, err
	}
	return w.record(ctx, run.token, oc)
}

// driveOutcome maps a finished batch: anything created → added (with the
// refused count); only existing intents → duplicate, unless this drop's own
// earlier attempt made them; only refusals → failed; nothing to publish
// (every file empty) → failed. A per-file error that is not a known
// refusal (a database hiccup, a context) is infrastructure: the batch is
// idempotent, so the same token simply runs it again.
func driveOutcome(p publicationrequest.BatchProgress, wasCalled bool, it Item, a Alias) (*outcome, error) {
	if p.Failed > 0 {
		if _, ok := driveReason(p.FirstError); !ok {
			return nil, errors.New("watchfolder: drive batch hit a transient per-file error")
		}
	}
	oc := &outcome{item: it, alias: a, failedFiles: p.Failed}
	switch {
	case p.Created > 0 || (p.Existing > 0 && wasCalled):
		oc.state = StateAdded
	case p.Existing > 0:
		oc.state = StateDuplicate
	case p.Failed > 0:
		oc.state = StateFailed
	default:
		oc.state, oc.reason = StateFailed, ReasonDriveNothing
		return oc, nil
	}
	if p.Failed > 0 {
		oc.reason, _ = driveReason(p.FirstError)
	}
	return oc, nil
}

func (w *Worker) record(ctx context.Context, token string, oc *outcome) (*outcome, error) {
	if err := w.cfg.Ledger.Finish(ctx, nil, token, oc.state, oc.reason, 0, oc.failedFiles); err != nil {
		return nil, err
	}
	return oc, nil
}

// driveReason maps the publication service's refusals to reason codes;
// ok=false means the error is not a refusal (retry later).
func driveReason(err error) (Reason, bool) {
	for _, m := range []struct {
		err error
		r   Reason
	}{
		{publicationrequest.ErrUnsupported, ReasonDriveDisabled},
		{publicationrequest.ErrNotAllowed, ReasonDriveNotAllowed},
		{publicationrequest.ErrPrivate, ReasonDrivePrivateRemote},
		{publicationrequest.ErrUnavailable, ReasonDriveUnavailable},
		{publicationrequest.ErrUnknownNode, ReasonDriveUnknownNode},
		{publicationrequest.ErrOtherNode, ReasonDriveOtherNode},
		{publicationrequest.ErrSource, ReasonDriveRefused},
		{publicationrequest.ErrInvalid, ReasonDriveRefused},
		{publicationrequest.ErrUserFolder, ReasonDriveRefused},
		{publicationrequest.ErrDuplicate, ReasonDriveRefused},
		{publicationrequest.ErrFinal, ReasonDriveRefused},
		{publicationrequest.ErrNotReady, ReasonDriveRefused},
		{publicationintent.ErrInvalid, ReasonDriveRefused},
		{publicationintent.ErrNotFound, ReasonDriveRefused},
		{publicationintent.ErrNodeMismatch, ReasonDriveRefused},
	} {
		if errors.Is(err, m.err) {
			return m.r, true
		}
	}
	return "", false
}
