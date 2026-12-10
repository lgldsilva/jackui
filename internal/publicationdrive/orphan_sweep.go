package publicationdrive

import (
	"bytes"
	"context"
	"database/sql"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"time"

	"github.com/lgldsilva/jackui/internal/publicationintent"
)

// CANCEL-ORPHAN SWEEP (#350).
//
// Cancel fences the worker out of a publishing intent, but a data PUT whose
// last chunk was already on the wire can still complete on Drive: the
// pre-generated file then exists while the intent ended failed/cancelled
// and nothing will ever adopt it — unless the owner restages it, which
// reuses the journaled id. The sweep closes that gap for intents that stay
// cancelled past a grace period (long enough for any straggling request of
// the fenced worker to have ended): it trashes the journaled file (Drive
// keeps it in the trash for 30 days: recoverable, never destroyed here) and
// forgets the journal row, so a later restage starts from a fresh id.
//
// Ordering is what makes it safe against a concurrent restage: the intent
// row is locked (FOR UPDATE SKIP LOCKED) and re-checked to be cancelled,
// unleased and without a remote identity, the journal row is locked, the
// file is trashed and the row deleted, all inside ONE transaction. Restage
// and Claim update the intent row, so they wait for it; once it commits, a
// restaged intent finds no journal row and generates a new id. A crash after
// the trash and before the commit leaves the row: the next sweep trashes the
// (already trashed) file again and forgets it. No new state is needed.

const (
	// DefaultOrphanGrace is how long an intent must stay cancelled before its
	// journaled file is swept.
	DefaultOrphanGrace = 30 * time.Minute
	// defaultOrphanBatch bounds the intents one Sweep looks at.
	defaultOrphanBatch = 20
	// orphanCallTimeout bounds each intent's Drive calls (and so the time its
	// intent row stays locked, which a concurrent Restage waits out).
	orphanCallTimeout = 15 * time.Second
)

// OrphanSweeper trashes the Drive file a cancelled intent may have left.
type OrphanSweeper struct {
	DB       *sql.DB
	Provider *Provider
	// Grace is how long an intent must have been cancelled; zero means
	// DefaultOrphanGrace.
	Grace time.Duration
	// Batch bounds the intents per Sweep; zero means defaultOrphanBatch.
	Batch int
}

// SweepResult counts what one Sweep did.
type SweepResult struct {
	Trashed   int // files moved to the trash
	Forgotten int // journal rows dropped (trashed, never created, or moved away)
	Failed    int // intents left for the next sweep
}

const qOrphanCandidates = `SELECT i.id FROM publication_intents i
 JOIN publication_drive_uploads u ON u.account_id=i.target_account_id AND u.destination_id=i.destination_id
  AND u.idempotency_key='publication-intent:'||i.id
 WHERE i.state='failed' AND i.failure=$1 AND i.remote_object_id IS NULL AND i.lease_owner IS NULL
  AND i.updated_at < clock_timestamp() - ($2 * interval '1 microsecond')
 ORDER BY random() LIMIT $3`

const qLockOrphanIntent = `SELECT target_account_id, destination_id FROM publication_intents
 WHERE id=$1 AND state='failed' AND failure=$2 AND remote_object_id IS NULL AND lease_owner IS NULL
  AND updated_at < clock_timestamp() - ($3 * interval '1 microsecond')
 FOR UPDATE SKIP LOCKED`

// Sweep looks at up to Batch cancelled intents with a journaled Drive file,
// picked at random so intents that keep failing (another account
// authenticated, a shared drive gone) cannot starve the others, and sweeps
// each one. An error on one intent is counted and left for a later sweep;
// only a failure to list candidates is returned.
func (s *OrphanSweeper) Sweep(ctx context.Context) (SweepResult, error) {
	var res SweepResult
	if s == nil || s.DB == nil || s.Provider == nil || ctx == nil {
		return res, ErrUnsupported
	}
	ids, err := s.candidates(ctx)
	if err != nil {
		return res, err
	}
	for _, id := range ids {
		outcome, err := s.sweepOne(ctx, id)
		switch {
		case err != nil:
			res.Failed++
		case outcome == orphanTrashed:
			res.Trashed++
			res.Forgotten++
		case outcome == orphanForgotten:
			res.Forgotten++
		}
	}
	return res, ctx.Err()
}

func (s *OrphanSweeper) grace() time.Duration {
	if s.Grace > 0 {
		return s.Grace
	}
	return DefaultOrphanGrace
}

func (s *OrphanSweeper) candidates(ctx context.Context) ([]string, error) {
	batch := s.Batch
	if batch <= 0 {
		batch = defaultOrphanBatch
	}
	rows, err := s.DB.QueryContext(ctx, qOrphanCandidates, publicationintent.CancelledFailure, s.grace().Microseconds(), batch)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var ids []string
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			return nil, err
		}
		ids = append(ids, id)
	}
	return ids, rows.Err()
}

type orphanOutcome int

const (
	orphanSkipped orphanOutcome = iota
	orphanForgotten
	orphanTrashed
)

// sweepOne sweeps one intent inside one transaction (see the file doc).
func (s *OrphanSweeper) sweepOne(ctx context.Context, id string) (orphanOutcome, error) {
	tx, err := s.DB.BeginTx(ctx, nil)
	if err != nil {
		return orphanSkipped, err
	}
	defer func() { _ = tx.Rollback() }()
	row, found, err := s.lockOrphan(ctx, tx, id)
	if err != nil || !found {
		return orphanSkipped, err
	}
	callCtx, cancel := context.WithTimeout(ctx, orphanCallTimeout)
	trashed, err := s.Provider.trashOrphan(callCtx, row.account, row.fileID, row.folderID)
	cancel()
	if err != nil {
		return orphanSkipped, err
	}
	if _, err := tx.ExecContext(ctx, `DELETE FROM publication_drive_uploads
	 WHERE account_id=$1 AND destination_id=$2 AND idempotency_key=$3`, row.account, row.destination, row.key); err != nil {
		return orphanSkipped, err
	}
	if err := tx.Commit(); err != nil {
		return orphanSkipped, err
	}
	if trashed {
		return orphanTrashed, nil
	}
	return orphanForgotten, nil
}

// orphanRow is a locked cancelled intent and its journaled Drive file.
type orphanRow struct {
	account, destination, key string
	fileID, folderID          string
}

// lockOrphan locks the intent (still cancelled, unleased, past grace) and
// its journal row; found=false when either is gone or the intent is locked
// by someone else (restaged, claimed) meanwhile.
func (s *OrphanSweeper) lockOrphan(ctx context.Context, tx *sql.Tx, id string) (orphanRow, bool, error) {
	row := orphanRow{key: "publication-intent:" + id}
	err := tx.QueryRowContext(ctx, qLockOrphanIntent, id, publicationintent.CancelledFailure, s.grace().Microseconds()).Scan(&row.account, &row.destination)
	if err == nil {
		err = tx.QueryRowContext(ctx, `SELECT drive_file_id, drive_folder_id FROM publication_drive_uploads
		 WHERE account_id=$1 AND destination_id=$2 AND idempotency_key=$3 FOR UPDATE`, row.account, row.destination, row.key).Scan(&row.fileID, &row.folderID)
	}
	if errors.Is(err, sql.ErrNoRows) {
		return orphanRow{}, false, nil
	}
	return row, err == nil, err
}

// trashOrphan moves the journaled file to the trash when it exists, is not
// trashed yet and still sits in the folder it was created in. trashed=false
// with no error: nothing to trash (never created, already trashed, or moved
// elsewhere by someone — then it is theirs, and only the journal forgets it).
func (p *Provider) trashOrphan(ctx context.Context, account, fileID, folderID string) (bool, error) {
	c, base, _, err := p.config()
	if err != nil {
		return false, err
	}
	if !p.EnableWrites {
		return false, ErrUnsupported
	}
	m, err := p.getFile(ctx, c, base, account, fileID) // checks the account first
	switch {
	case isHTTP(err, http.StatusNotFound), errors.Is(err, errTrashedObject):
		return false, nil
	case err != nil:
		return false, err
	case !containsString(m.Parents, folderID):
		return false, nil
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPatch, base+"/files/"+url.PathEscape(fileID)+"?supportsAllDrives=true&fields=id%2Ctrashed", bytes.NewReader([]byte(`{"trashed":true}`)))
	if err != nil {
		return false, err
	}
	req.Header.Set("Authorization", "Bearer "+p.Token)
	req.Header.Set("Content-Type", "application/json; charset=UTF-8")
	resp, err := p.do(ctx, c, req)
	if err != nil {
		return false, err
	}
	defer resp.Body.Close()
	switch resp.StatusCode {
	case http.StatusOK:
		return true, nil
	case http.StatusNotFound:
		return false, nil
	}
	return false, fmt.Errorf("trash orphaned Drive file: %w", httpStatus(resp))
}
