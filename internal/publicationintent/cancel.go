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
	var have int64
	switch err := s.db.QueryRowContext(ctx, qIntentOwner, id).Scan(&have); {
	case errors.Is(err, sql.ErrNoRows):
		return Intent{}, ErrNotFound
	case err != nil:
		return Intent{}, err
	case have != owner:
		return Intent{}, ErrNotFound
	}
	return Intent{}, ErrConflict
}
