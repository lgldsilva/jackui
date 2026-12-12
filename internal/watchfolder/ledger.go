package watchfolder

import (
	"context"
	"database/sql"
	"errors"
	"time"

	"github.com/lgldsilva/jackui/internal/dbutil"
	"github.com/lgldsilva/jackui/internal/watchfolder/held"
)

// Ledger states.
const (
	StateClaimed   = "claimed"
	StateAdded     = "added"
	StateDuplicate = "duplicate"
	StateFailed    = "failed"
	// StateHeld: a Drive drop under _paused/_review waits for its owner;
	// StateStart: the owner started it, the primary's scanner runs it.
	StateHeld  = "held"
	StateStart = "start"
)

// Why a held item waits, and the error for a missing one (package held).
const (
	HoldPaused = held.Paused
	HoldReview = held.Review
)

// ErrHeldNotFound is held.ErrNotFound.
var ErrHeldNotFound = held.ErrNotFound

// LedgerRow is one watch_folder_items row.
type LedgerRow struct {
	ID                                  int64
	InfoHash, Destination, Alias, Token string
	ProcessingPath, FileName            string
	Subdir, Modifiers                   string
	State                               string
	Reason                              Reason
	OwnerID                             int
	DownloadID                          int64
	TotalSize                           int64
	FileCount, FailedFiles              int
	BackendCalled                       bool
	// Held items: the magnet the run publishes, why it waits, seed asked.
	Magnet, Hold string
	Seed         bool
	CreatedAt    time.Time
}

// final reports whether the row has an outcome (only the move is left).
func (r LedgerRow) final() bool { return r.State != StateClaimed }

type claimOutcome int

const (
	claimFresh     claimOutcome = iota // this token owns the row (new or taken over)
	claimResume                        // the row already belongs to this token
	claimDuplicate                     // the torrent was already added/present for the destination
	claimBusy                          // another drop of it is still being processed
)

// Ledger is the PostgreSQL ledger of claimed files.
type Ledger struct{ db *dbutil.DB }

// NewLedger wraps the shared pool.
func NewLedger(pool *sql.DB) *Ledger { return &Ledger{db: dbutil.Wrap(pool)} }

const (
	ledgerCols = `id, info_hash, destination, alias, claim_token, processing_path, file_name, subdir, modifiers, state, reason,
	 owner_id, COALESCE(download_id, 0), total_size, file_count, failed_files, backend_called_at IS NOT NULL,
	 magnet, hold, seed, created_at`
	qLedgerInsert = `INSERT INTO watch_folder_items(info_hash, destination, alias, claim_token, processing_path, file_name, subdir, modifiers, state, owner_id, total_size, file_count)
	 VALUES(?, ?, ?, ?, ?, ?, ?, ?, 'claimed', ?, ?, ?) ON CONFLICT (info_hash, destination) DO NOTHING`
	qLedgerTakeover = `UPDATE watch_folder_items SET claim_token=?, processing_path=?, file_name=?, alias=?, subdir=?, modifiers=?,
	 state='claimed', reason='', owner_id=?, download_id=NULL, total_size=?, file_count=?, failed_files=0, attempts=0,
	 magnet='', hold='', seed=false,
	 backend_called_at=CASE WHEN state='added' THEN backend_called_at END, updated_at=now()
	 WHERE info_hash=? AND destination=? AND claim_token=? AND state=?`
)

func scanLedger(row interface{ Scan(...any) error }) (LedgerRow, error) {
	var r LedgerRow
	var reason string
	err := row.Scan(&r.ID, &r.InfoHash, &r.Destination, &r.Alias, &r.Token, &r.ProcessingPath, &r.FileName, &r.Subdir, &r.Modifiers,
		&r.State, &reason, &r.OwnerID, &r.DownloadID, &r.TotalSize, &r.FileCount, &r.FailedFiles, &r.BackendCalled,
		&r.Magnet, &r.Hold, &r.Seed, &r.CreatedAt)
	r.Reason = Reason(reason)
	return r, err
}

// Claim records r (state claimed) for its (infohash, destination). An
// existing row decides: the same token resumes; added (with no refused
// file) or duplicate makes this drop a duplicate; failed — or claimed by a token whose file alive() says
// is gone — is taken over; claimed by a live file is busy.
func (l *Ledger) Claim(ctx context.Context, r LedgerRow, alive func(processingPath string) bool) (LedgerRow, claimOutcome, error) {
	if err := l.dropStaleClaim(ctx, r); err != nil {
		return LedgerRow{}, 0, err
	}
	for range 3 {
		have, inserted, err := l.insertOrRead(ctx, r)
		if err != nil {
			return LedgerRow{}, 0, err
		}
		if inserted {
			r.State, r.Reason, r.BackendCalled, r.DownloadID, r.FailedFiles = StateClaimed, "", false, 0, 0
			return r, claimFresh, nil
		}
		if have == nil {
			continue // the conflicting row went away: insert again
		}
		if out, decided := judge(*have, r, alive); decided {
			return *have, out, nil
		}
		if ok, err := l.takeover(ctx, *have, r); err != nil || ok {
			// A partly refused pack keeps "called": its intents are this
			// item's own work, so a re-run that only finds them is added.
			called := have.State == StateAdded && have.BackendCalled
			r.State, r.Reason, r.BackendCalled, r.DownloadID, r.FailedFiles = StateClaimed, "", called, 0, 0
			return r, claimFresh, err
		}
	}
	return LedgerRow{}, 0, errors.New("watchfolder: ledger row keeps changing")
}

// insertOrRead inserts r as a fresh claim or reads the row it conflicts
// with (nil when that row vanished meanwhile).
func (l *Ledger) insertOrRead(ctx context.Context, r LedgerRow) (*LedgerRow, bool, error) {
	res, err := l.db.ExecContext(ctx, qLedgerInsert, r.InfoHash, r.Destination, r.Alias, r.Token, r.ProcessingPath, r.FileName,
		r.Subdir, r.Modifiers, r.OwnerID, r.TotalSize, r.FileCount)
	if err != nil {
		return nil, false, err
	}
	if n, _ := res.RowsAffected(); n == 1 {
		return nil, true, nil
	}
	have, err := scanLedger(l.db.QueryRowContext(ctx, `SELECT `+ledgerCols+` FROM watch_folder_items WHERE info_hash=? AND destination=?`, r.InfoHash, r.Destination))
	if errors.Is(err, sql.ErrNoRows) {
		return nil, false, nil
	}
	if err != nil {
		return nil, false, err
	}
	return &have, false, nil
}

// dropStaleClaim drops a claim of r's token for another (torrent,
// destination) — the alias was edited across a restart — so r re-keys it.
func (l *Ledger) dropStaleClaim(ctx context.Context, r LedgerRow) error {
	_, err := l.db.ExecContext(ctx, `DELETE FROM watch_folder_items WHERE claim_token=? AND state='claimed' AND (info_hash<>? OR destination<>?)`,
		r.Token, r.InfoHash, r.Destination)
	return err
}

// judge decides a conflict that needs no write; decided=false means take
// over. A duplicate row records nothing this folder added (the owner
// already had it), so it is taken over: the backend dedups on its own, and
// a torrent removed meanwhile is added again.
func judge(have, r LedgerRow, alive func(string) bool) (claimOutcome, bool) {
	switch {
	case have.Token == r.Token:
		return claimResume, true
	case have.State == StateAdded && have.FailedFiles > 0:
		return 0, false // a partly refused pack: a re-drop fills what is missing
	case have.State == StateAdded || have.State == StateHeld || have.State == StateStart:
		return claimDuplicate, true
	case have.State == StateClaimed && alive(have.ProcessingPath):
		return claimBusy, true
	}
	return 0, false
}

func (l *Ledger) takeover(ctx context.Context, have, r LedgerRow) (bool, error) {
	res, err := l.db.ExecContext(ctx, qLedgerTakeover, r.Token, r.ProcessingPath, r.FileName, r.Alias, r.Subdir, r.Modifiers,
		r.OwnerID, r.TotalSize, r.FileCount, have.InfoHash, have.Destination, have.Token, have.State)
	if err != nil {
		return false, err
	}
	n, _ := res.RowsAffected()
	return n == 1, nil
}

// ByToken reads the row a claim token owns.
func (l *Ledger) ByToken(ctx context.Context, token string) (LedgerRow, bool, error) {
	r, err := scanLedger(l.db.QueryRowContext(ctx, `SELECT `+ledgerCols+` FROM watch_folder_items WHERE claim_token=?`, token))
	if errors.Is(err, sql.ErrNoRows) {
		return LedgerRow{}, false, nil
	}
	return r, err == nil, err
}

// errNotRunnable: the item is no longer claimed or started (its owner
// discarded it meanwhile): nothing to run.
var errNotRunnable = errors.New("watchfolder: item no longer runnable")

// MarkCalled records that the backend is about to be called for token and
// returns how many attempts (this one included) the claim has made. A row
// no longer claimed or started (discarded) is errNotRunnable.
func (l *Ledger) MarkCalled(ctx context.Context, token string) (int, error) {
	var n int
	err := l.db.QueryRowContext(ctx, `UPDATE watch_folder_items SET backend_called_at=now(), attempts=attempts+1, updated_at=now()
	 WHERE claim_token=? AND state IN ('claimed', 'start') RETURNING attempts`, token).Scan(&n)
	if errors.Is(err, sql.ErrNoRows) {
		return 0, errNotRunnable
	}
	return n, err
}

type execer interface {
	ExecContext(ctx context.Context, query string, args ...any) (sql.Result, error)
}

// Finish records token's outcome, through x (a transaction) when given.
func (l *Ledger) Finish(ctx context.Context, x execer, token, state string, reason Reason, downloadID int64, failedFiles int) error {
	if x == nil {
		x = l.db
	}
	var dl any
	if downloadID > 0 {
		dl = downloadID
	}
	// Only a claimed or started row takes an outcome: an item discarded
	// while its run was in flight keeps the discard.
	return one(x.ExecContext(ctx, `UPDATE watch_folder_items SET state=?, reason=?, download_id=?, failed_files=?, updated_at=now()
	 WHERE claim_token=? AND state IN ('claimed', 'start')`,
		state, string(reason), dl, failedFiles, token))
}

func one(res sql.Result, err error) error {
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n != 1 {
		return errors.New("watchfolder: ledger row not found")
	}
	return nil
}
