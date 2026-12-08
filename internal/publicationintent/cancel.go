package publicationintent

import (
	"context"
	"database/sql"
	"errors"
)

// CancelledFailure is the failure an owner's cancellation records.
const CancelledFailure = "cancelled"

// Cancel ends the owner's intent while it is still staged or publishing:
// it becomes failed (CancelledFailure) and its lease is dropped, so the
// worker's next renewal or commit loses the CAS and the upload context is
// fenced. ErrNotFound when the owner has no such intent, ErrConflict once
// it is past the point a cancellation can stop (remote created or final).
func (s *Store) Cancel(ctx context.Context, owner int64, id string) (Intent, error) {
	if !s.valid() || ctx == nil || owner <= 0 || id == "" {
		return Intent{}, ErrInvalid
	}
	out, err := scanIntent(s.db.QueryRowContext(ctx, qCancelIntent, id, owner, CancelledFailure))
	if !errors.Is(err, ErrNotFound) {
		return out, NodeFenced(err)
	}
	return Intent{}, s.whyNotOwned(ctx, owner, id)
}

// Restage stages the owner's failed intent again (a cancelled one, or one
// that failed before the provider reported a remote identity), so asking
// to publish it once more runs it. ErrNotFound when the owner has no such
// intent, ErrConflict when it is not failed or already has a remote.
func (s *Store) Restage(ctx context.Context, owner int64, id string) (Intent, error) {
	if !s.valid() || ctx == nil || owner <= 0 || id == "" {
		return Intent{}, ErrInvalid
	}
	out, err := scanIntent(s.db.QueryRowContext(ctx, qRestageIntent, id, owner))
	if !errors.Is(err, ErrNotFound) {
		return out, err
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
