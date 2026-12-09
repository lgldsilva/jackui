package publicationintent

import (
	"context"
	"database/sql"
	"errors"
)

// Archive marks the owner's publication archived: it leaves the normal
// Downloads tabs and, when it seeds from Drive, the primary's reconciler
// stops that seed (the request itself, SeedRequested, is kept as the
// owner's intent). Allowed in any state; the publication's state, revision
// and lease are not touched. ErrNotFound when the owner has no such intent.
// Idempotent: the first archived_at is kept.
func (s *Store) Archive(ctx context.Context, owner int64, id string) (Intent, error) {
	return s.setArchived(ctx, qArchiveIntent, owner, id)
}

// Unarchive brings the owner's publication back; a seed still requested
// resumes on the primary's next reconcile. ErrNotFound when the owner has no
// such intent. Idempotent.
func (s *Store) Unarchive(ctx context.Context, owner int64, id string) (Intent, error) {
	return s.setArchived(ctx, qUnarchiveIntent, owner, id)
}

func (s *Store) setArchived(ctx context.Context, query string, owner int64, id string) (Intent, error) {
	if !s.valid() || ctx == nil || owner <= 0 || id == "" {
		return Intent{}, ErrInvalid
	}
	var got string
	if err := s.db.QueryRowContext(ctx, query, id, owner).Scan(&got); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return Intent{}, ErrNotFound
		}
		return Intent{}, err
	}
	return scanArchivedIntent(s.db.QueryRowContext(ctx, qIntentByIDArchived, id))
}

// archivedScanner appends the archive column to an intent row's columns.
type archivedScanner struct {
	row interface{ Scan(...any) error }
	at  *sql.NullTime
}

func (a archivedScanner) Scan(dest ...any) error {
	return a.row.Scan(append(dest, a.at)...)
}

// scanArchivedIntent reads an intent selected with its archive column
// (qIntentsByOwner, qIntentByIDArchived).
func scanArchivedIntent(row interface{ Scan(...any) error }) (Intent, error) {
	var at sql.NullTime
	in, err := scanIntent(archivedScanner{row: row, at: &at})
	if err != nil {
		return Intent{}, err
	}
	if at.Valid {
		t := at.Time
		in.ArchivedAt = &t
	}
	return in, nil
}

// Archived reports whether the owner archived the publication (as read by
// ForOwner, Archive or Unarchive).
func (in Intent) Archived() bool { return in.ArchivedAt != nil }
