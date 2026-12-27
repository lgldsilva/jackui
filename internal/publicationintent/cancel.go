package publicationintent

import (
	"context"
	"database/sql"
	"errors"

	"github.com/lgldsilva/jackui/internal/dbutil"
)

// CancelledFailure is the failure an owner's cancellation records.
const CancelledFailure = "cancelled"

// Cancel ends the owner's intent while it is still staged or publishing:
// it becomes failed (CancelledFailure) and its lease is dropped, so the
// worker's next renewal or commit loses the CAS and the upload context is
// fenced. ErrNotFound when the owner has no such intent, ErrConflict once
// it is past the point a cancellation can stop (remote created or final).
func (s *Store) Cancel(ctx context.Context, owner int64, id string) (Intent, error) {
	return s.CancelSample(ctx, owner, id, 0)
}
func (s *Store) CancelSample(ctx context.Context, owner int64, id string, n int64) (Intent, error) {
	if !s.valid() || ctx == nil || owner <= 0 || id == "" {
		return Intent{}, ErrInvalid
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return Intent{}, err
	}
	defer func() { _ = tx.Rollback() }()
	out, err := scanIntent(tx.QueryRowContext(ctx, qCancelIntent, id, owner, CancelledFailure))
	if err == nil {
		err = recordGoal(ctx, tx, out, func(key string) (int64, bool) {
			if key == id {
				return n, true
			}
			return 0, false
		})
	}
	if err == nil {
		err = tx.Commit()
	} else {
		_ = tx.Rollback()
	}
	if !errors.Is(err, ErrNotFound) {
		return s.withArchive(ctx, out, NodeFenced(err))
	}
	return Intent{}, s.whyNotOwned(ctx, owner, id)
}

// Restage stages the owner's cancelled intent again (never one that failed
// for another reason, nor one with a remote identity), so asking to publish
// it once more runs it. ErrNotFound when the owner has no such intent,
// ErrConflict otherwise.
func (s *Store) Restage(ctx context.Context, owner int64, id string) (Intent, error) {
	if !s.valid() || ctx == nil || owner <= 0 || id == "" {
		return Intent{}, ErrInvalid
	}
	tx, err := s.db.BeginTx(ctx, &sql.TxOptions{Isolation: sql.LevelReadCommitted})
	if err != nil {
		return Intent{}, err
	}
	defer func() { _ = tx.Rollback() }()
	if err := useFiles(ctx, tx); err != nil {
		return Intent{}, err
	}
	out, err := scanIntent(tx.QueryRowContext(ctx, qRestageIntent, id, owner, CancelledFailure))
	if err == nil {
		err = tx.Commit()
	} else {
		_ = tx.Rollback()
	}
	if !errors.Is(err, ErrNotFound) {
		return s.withArchive(ctx, out, NodeFenced(err))
	}
	return Intent{}, s.whyNotOwned(ctx, owner, id)
}

// whyNotOwned explains a guarded update that matched no row: ErrNotFound
// when the owner has no such intent, ErrConflict when its state forbade it.
func (s *Store) whyNotOwned(ctx context.Context, owner int64, id string) error {
	var have int64
	switch err := s.db.QueryRowContext(ctx, qIntentOwner, id).Scan(&have); {
	case errors.Is(err, sql.ErrNoRows):
		return ErrNotFound
	case err != nil:
		return err
	case have != owner:
		return ErrNotFound
	}
	return ErrConflict
}

// useFiles waits for a removal of downloaded files that is under way: the
// publication is then either seen by it or finds the file gone.
func useFiles(ctx context.Context, tx *sql.Tx) error {
	_, err := tx.ExecContext(ctx, dbutil.FilesUseLockSQL)
	return err
}
