// Package publicationprogress shares the live progress of the Drive uploads a
// node runs (bytes read and speed per intent) through PostgreSQL, so every
// node can show it: the in-memory counter only exists on the node running the
// upload.
package publicationprogress

import (
	"context"
	"database/sql"
	"errors"
	"time"

	"github.com/lgldsilva/jackui/internal/nodelease"
)

// StaleAfter is how old a row may be and still count: past it the node that
// wrote it stopped reporting (crashed, cut off), and its numbers would lie.
const StaleAfter = 30 * time.Second

// maxIntentID bounds an intent id (the table's CHECK).
const maxIntentID = 200

// ErrInvalid reports a bad argument (no write is attempted).
var ErrInvalid = errors.New("publicationprogress: invalid argument")

// Snapshot is one upload's progress.
type Snapshot struct {
	IntentID string
	NodeID   string
	Bytes    int64
	RateBps  int64
}

// Store reads and writes publication_progress (migration 0039).
type Store struct{ db *sql.DB }

// New wraps the shared pool.
func New(db *sql.DB) (*Store, error) {
	if db == nil {
		return nil, ErrInvalid
	}
	return &Store{db: db}, nil
}

const (
	qUpsert = `INSERT INTO publication_progress (intent_id, node_id, bytes, rate_bps, updated_at)
	 SELECT i, $1, b, r, clock_timestamp() FROM unnest($2::text[], $3::bigint[], $4::bigint[]) AS u(i, b, r)
	 ON CONFLICT (intent_id) DO UPDATE SET node_id = EXCLUDED.node_id, bytes = EXCLUDED.bytes,
	   rate_bps = EXCLUDED.rate_bps, updated_at = EXCLUDED.updated_at`
	qDeleteOthers = `DELETE FROM publication_progress WHERE node_id = $1 AND NOT (intent_id = ANY($2::text[]))`
	qFresh        = `SELECT intent_id, node_id, bytes, rate_bps FROM publication_progress
	 WHERE updated_at > clock_timestamp() - make_interval(secs => $1)`
)

// Replace makes snaps the whole progress of nodeID: each is written, and the
// node's rows for uploads no longer running are removed.
func (s *Store) Replace(ctx context.Context, nodeID string, snaps []Snapshot) error {
	if s == nil || s.db == nil || ctx == nil || !nodelease.ValidNodeID(nodeID) {
		return ErrInvalid
	}
	ids := make([]string, 0, len(snaps))
	bytes := make([]int64, 0, len(snaps))
	rates := make([]int64, 0, len(snaps))
	for _, sn := range snaps {
		if sn.IntentID == "" || len(sn.IntentID) > maxIntentID {
			continue
		}
		ids = append(ids, sn.IntentID)
		bytes = append(bytes, max(sn.Bytes, 0))
		rates = append(rates, max(sn.RateBps, 0))
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()
	if len(ids) > 0 {
		if _, err := tx.ExecContext(ctx, qUpsert, nodeID, ids, bytes, rates); err != nil {
			return err
		}
	}
	if _, err := tx.ExecContext(ctx, qDeleteOthers, nodeID, ids); err != nil {
		return err
	}
	return tx.Commit()
}

// Fresh lists every upload some node reported within StaleAfter.
func (s *Store) Fresh(ctx context.Context) (map[string]Snapshot, error) {
	if s == nil || s.db == nil || ctx == nil {
		return nil, ErrInvalid
	}
	rows, err := s.db.QueryContext(ctx, qFresh, StaleAfter.Seconds())
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[string]Snapshot{}
	for rows.Next() {
		var sn Snapshot
		if err := rows.Scan(&sn.IntentID, &sn.NodeID, &sn.Bytes, &sn.RateBps); err != nil {
			return nil, err
		}
		out[sn.IntentID] = sn
	}
	return out, rows.Err()
}
