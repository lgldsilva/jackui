package publicationseed

import (
	"context"
	"database/sql"
	"errors"
	"strings"

	"github.com/lgldsilva/jackui/internal/downloads"
	"github.com/lgldsilva/jackui/internal/seedgoal"
)

// maxBatch bounds one tick's scan of the pending requests.
const maxBatch = 500

// maxPackBatch bounds the re-read of one pack's pending requests (a torrent
// with more files than this never seeds from Drive).
const maxPackBatch = 20000

// maxErrorLen mirrors 0027's CHECK on seed_error.
const maxErrorLen = 1024

const (
	// qPending: verified direct publications asked to seed and not linked,
	// whose (enabled) destination is mounted on the primary; an archived
	// publication starts no seed until unarchived.
	qPendingBase = `SELECT i.id, i.owner_id, i.source_path, i.display_name, i.remote_dir, i.content_size, d.seed_path, i.seed_error,i.target_account_id,i.destination_id,
	 NOT EXISTS (SELECT 1 FROM publication_drive_grants g JOIN users u ON u.id = g.user_id
	   WHERE g.user_id = i.owner_id AND g.account_id = i.target_account_id AND g.logical_id = i.destination_id
	     AND u.status = 'active' AND u.role IN ('user', 'admin'))
	 FROM publication_intents i JOIN publication_drive_destinations d
	   ON d.account_id = i.target_account_id AND d.logical_id = i.destination_id
	 WHERE i.state = 'remote_verified' AND i.seed_requested AND i.seed_download_id IS NULL
	   AND i.source_path LIKE 'swarm/%' AND d.seed_path <> '' AND d.enabled
	   AND NOT EXISTS (SELECT 1 FROM publication_intent_archives a WHERE a.intent_id = i.id)`
	// qPending: healthy candidates first (oldest first), then the ones with
	// a recorded refusal ROTATING by id after $2 (the reconciler's cursor),
	// so a large backlog of waiting candidates (a pack missing a file) never
	// starves a later one whose cause cleared.
	qPending = qPendingBase + `
	 ORDER BY (i.seed_error <> ''), (i.seed_error <> '' AND i.id <= $2),
	   CASE WHEN i.seed_error = '' THEN EXISTS(SELECT 1 FROM publication_tracker_domains tr
       WHERE tr.owner_id=i.owner_id AND tr.info_hash=i.asset_version
         AND (tr.domain='amigos-share.club' OR tr.domain LIKE '%.amigos-share.club')) END DESC,
     CASE WHEN i.seed_error = '' THEN i.created_at END, i.id LIMIT $1`
	// qPendingTorrent: one owner's pending candidates of one torrent, for a
	// pack larger than (or cut by) the qPending batch.
	qPendingTorrent = qPendingBase + `
	   AND i.owner_id = $2 AND i.source_path LIKE 'swarm/' || $3 || '/%' AND d.seed_path = $4 AND i.target_account_id=$5 AND i.destination_id=$6
	 ORDER BY i.created_at, i.id LIMIT $1`
	// qLinked is unbounded on purpose: the orphan sweep must see EVERY
	// referenced row. Both joins are on whole primary keys, so they repeat no
	// intent; as subqueries they were priced per file, which made PostgreSQL
	// JIT-compile the query at every tick once packs had thousands of files.
	qLinked = `SELECT i.id, i.owner_id, i.source_path, i.seed_requested, i.seed_download_id, i.seed_error,
	 a.intent_id IS NOT NULL,
	 i.target_account_id || '/' || i.destination_id,
	 g.user_id IS NULL
	 FROM publication_intents i
	 LEFT JOIN publication_intent_archives a ON a.intent_id = i.id
	 LEFT JOIN (publication_drive_grants g JOIN users u
	   ON u.id = g.user_id AND u.status = 'active' AND u.role IN ('user', 'admin'))
	   ON g.user_id = i.owner_id AND g.account_id = i.target_account_id AND g.logical_id = i.destination_id
	 WHERE i.seed_download_id IS NOT NULL ORDER BY i.created_at, i.id`
	qSetError       = `UPDATE publication_intents SET seed_error = $2 WHERE id = $1 AND seed_requested`
	qMarkUnseedable = `UPDATE publication_intents i SET seed_error = $1
	 WHERE i.seed_requested AND i.seed_download_id IS NULL AND i.seed_error <> $1
	   AND NOT EXISTS (SELECT 1 FROM publication_drive_destinations d
	     WHERE d.account_id = i.target_account_id AND d.logical_id = i.destination_id AND d.enabled AND d.seed_path <> '')`
	qLink = `UPDATE publication_intents SET seed_download_id = $2, seed_error = ''
	 WHERE id = $1 AND seed_requested AND seed_download_id IS NULL`
	qUnlink = `UPDATE publication_intents SET seed_download_id = NULL WHERE id = $1 AND seed_download_id = $2`
	qForget = `UPDATE publication_intents SET seed_download_id = NULL, seed_requested = false, seed_error = $3
	 WHERE id = $1 AND seed_download_id = $2 RETURNING owner_id,split_part(source_path,'/',2)`
	// qOrphans: kept rows no intent links. The grace period skips a row
	// another reconciler (an overlapping primary) is creating and linking.
	qOrphans = `SELECT d.id, d.user_id, lower(d.info_hash) FROM downloads d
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

func (s *PGIntents) Pending(ctx context.Context, after string) ([]Candidate, error) {
	return s.pending(ctx, qPending, maxBatch, after)
}

// PendingTorrent lists owner's pending candidates of the torrent infoHash
// (lower-case hex) on one destination mount, bounded by maxPackBatch. The
// first link of a pack that large is a long serial tick (a few queries and
// one bounded lstat per file), once.
func (s *PGIntents) PendingTorrent(ctx context.Context, infoHash string, scope Candidate) ([]Candidate, error) {
	return s.pending(ctx, qPendingTorrent, maxPackBatch, scope.OwnerID, strings.ToLower(infoHash), scope.SeedPath, scope.AccountID, scope.LogicalID)
}

func (s *PGIntents) pending(ctx context.Context, q string, args ...any) ([]Candidate, error) {
	rows, err := s.db.QueryContext(ctx, q, args...)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	var out []Candidate
	for rows.Next() {
		var c Candidate
		if err := rows.Scan(&c.IntentID, &c.OwnerID, &c.SourcePath, &c.DisplayName, &c.RemoteDir, &c.ContentSize, &c.SeedPath, &c.SeedError, &c.AccountID, &c.LogicalID, &c.NoGrant); err != nil {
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
		if err := rows.Scan(&l.IntentID, &l.OwnerID, &l.SourcePath, &l.Requested, &l.DownloadID, &l.SeedError, &l.Archived, &l.Destination, &l.NoGrant); err != nil {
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
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()
	var k seedgoal.Key
	err = tx.QueryRowContext(ctx, qForget, intentID, downloadID, truncateError(reason)).Scan(&k.Owner, &k.Hash)
	if errors.Is(err, sql.ErrNoRows) {
		return nil
	}
	if err != nil {
		return err
	}
	if err := seedgoal.Drive(ctx, tx, k, nil); err != nil {
		return err
	}
	return tx.Commit()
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
