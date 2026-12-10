package publicationseed

import (
	"context"
	"database/sql"
	"errors"

	"github.com/lgldsilva/jackui/internal/downloads"
)

// maxBatch bounds one tick's scan of the pending requests.
const maxBatch = 500

// maxErrorLen mirrors 0027's CHECK on seed_error.
const maxErrorLen = 1024

const (
	// qPending: verified direct publications asked to seed and not linked,
	// whose (enabled) destination is mounted on the primary; an archived
	// publication starts no seed until unarchived.
	qPending = `SELECT i.id, i.owner_id, i.source_path, i.display_name, i.remote_dir, i.content_size, d.seed_path, i.seed_error
	 FROM publication_intents i JOIN publication_drive_destinations d
	   ON d.account_id = i.target_account_id AND d.logical_id = i.destination_id
	 WHERE i.state = 'remote_verified' AND i.seed_requested AND i.seed_download_id IS NULL
	   AND i.source_path LIKE 'swarm/%' AND d.seed_path <> '' AND d.enabled
	   AND NOT EXISTS (SELECT 1 FROM publication_intent_archives a WHERE a.intent_id = i.id)
	 ORDER BY (i.seed_error <> ''), i.created_at, i.id LIMIT $1`
	// qLinked is unbounded on purpose: the orphan sweep must see EVERY
	// referenced row (seeds are few).
	qLinked = `SELECT i.id, i.owner_id, i.source_path, i.seed_requested, i.seed_download_id, i.seed_error,
	 EXISTS (SELECT 1 FROM publication_intent_archives a WHERE a.intent_id = i.id)
	 FROM publication_intents i WHERE i.seed_download_id IS NOT NULL ORDER BY i.created_at, i.id`
	qSetError       = `UPDATE publication_intents SET seed_error = $2 WHERE id = $1 AND seed_requested`
	qMarkUnseedable = `UPDATE publication_intents i SET seed_error = $1
	 WHERE i.seed_requested AND i.seed_download_id IS NULL AND i.seed_error <> $1
	   AND NOT EXISTS (SELECT 1 FROM publication_drive_destinations d
	     WHERE d.account_id = i.target_account_id AND d.logical_id = i.destination_id AND d.enabled AND d.seed_path <> '')`
	qLink = `UPDATE publication_intents SET seed_download_id = $2, seed_error = ''
	 WHERE id = $1 AND seed_requested AND seed_download_id IS NULL`
	qUnlink = `UPDATE publication_intents SET seed_download_id = NULL WHERE id = $1 AND seed_download_id = $2`
	qForget = `UPDATE publication_intents SET seed_download_id = NULL, seed_requested = false, seed_error = $3
	 WHERE id = $1 AND seed_download_id = $2`
	// qOrphans: kept rows no intent links. The grace period skips a row
	// another reconciler (an overlapping primary) is creating and linking.
	qOrphans = `SELECT d.id, d.user_id, d.info_hash FROM downloads d
	 WHERE d.keep_seeding AND d.created_at < now() - interval '5 minutes'
	   AND NOT EXISTS (SELECT 1 FROM publication_intents i WHERE i.seed_download_id = d.id)
	 ORDER BY d.id`
	qSeedRoots = `SELECT DISTINCT seed_path FROM publication_drive_destinations WHERE seed_path <> '' ORDER BY seed_path`
)

// PGIntents is Intents over PostgreSQL. Its writes touch only the seed
// columns: never the publication's state, revision or lease.
type PGIntents struct{ db *sql.DB }

// NewPGIntents wraps the shared pool.
func NewPGIntents(db *sql.DB) (*PGIntents, error) {
	if db == nil {
		return nil, errors.New("publicationseed: no database")
	}
	return &PGIntents{db: db}, nil
}

func (s *PGIntents) Pending(ctx context.Context) ([]Candidate, error) {
	rows, err := s.db.QueryContext(ctx, qPending, maxBatch)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	var out []Candidate
	for rows.Next() {
		var c Candidate
		if err := rows.Scan(&c.IntentID, &c.OwnerID, &c.SourcePath, &c.DisplayName, &c.RemoteDir, &c.ContentSize, &c.SeedPath, &c.SeedError); err != nil {
			return nil, err
		}
		out = append(out, c)
	}
	return out, rows.Err()
}

func (s *PGIntents) Linked(ctx context.Context) ([]Link, error) {
	rows, err := s.db.QueryContext(ctx, qLinked)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	var out []Link
	for rows.Next() {
		var l Link
		if err := rows.Scan(&l.IntentID, &l.OwnerID, &l.SourcePath, &l.Requested, &l.DownloadID, &l.SeedError, &l.Archived); err != nil {
			return nil, err
		}
		out = append(out, l)
	}
	return out, rows.Err()
}

func (s *PGIntents) SetError(ctx context.Context, intentID, reason string) error {
	_, err := s.db.ExecContext(ctx, qSetError, intentID, truncateError(reason))
	return err
}

func (s *PGIntents) MarkUnseedable(ctx context.Context, reason string) error {
	_, err := s.db.ExecContext(ctx, qMarkUnseedable, reason)
	return err
}

func (s *PGIntents) Link(ctx context.Context, intentID string, downloadID int64) (bool, error) {
	res, err := s.db.ExecContext(ctx, qLink, intentID, downloadID)
	if err != nil {
		return false, err
	}
	n, err := res.RowsAffected()
	return n == 1, err
}

func (s *PGIntents) Unlink(ctx context.Context, intentID string, downloadID int64) error {
	_, err := s.db.ExecContext(ctx, qUnlink, intentID, downloadID)
	return err
}

func (s *PGIntents) Forget(ctx context.Context, intentID string, downloadID int64, reason string) error {
	_, err := s.db.ExecContext(ctx, qForget, intentID, downloadID, truncateError(reason))
	return err
}

func (s *PGIntents) OrphanSeeds(ctx context.Context) ([]downloads.Download, error) {
	rows, err := s.db.QueryContext(ctx, qOrphans)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	var out []downloads.Download
	for rows.Next() {
		d := downloads.Download{KeepSeeding: true}
		if err := rows.Scan(&d.ID, &d.UserID, &d.InfoHash); err != nil {
			return nil, err
		}
		out = append(out, d)
	}
	return out, rows.Err()
}

func (s *PGIntents) SeedRoots(ctx context.Context) ([]string, error) {
	rows, err := s.db.QueryContext(ctx, qSeedRoots)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	var out []string
	for rows.Next() {
		var p string
		if err := rows.Scan(&p); err != nil {
			return nil, err
		}
		out = append(out, p)
	}
	return out, rows.Err()
}

func truncateError(reason string) string {
	if len(reason) > maxErrorLen {
		return reason[:maxErrorLen]
	}
	return reason
}
