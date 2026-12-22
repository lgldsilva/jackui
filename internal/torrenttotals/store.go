// Package torrenttotals keeps what the torrent engine forgets: the bytes a
// torrent moved, the time it ran and when it was last active, across restarts
// and re-adds. The engine counts from 0 each time a torrent is opened; the
// Recorder samples it and adds the differences to torrent_totals (migration
// 0042).
package torrenttotals

import (
	"context"
	"database/sql"
	"errors"
	"time"
)

// ErrInvalid reports a store without a database.
var ErrInvalid = errors.New("torrenttotals: invalid argument")

// Delta is what one node measured on one torrent since its previous write.
type Delta struct {
	InfoHash                      string // lowercase hex
	Downloaded, Uploaded          int64
	ActiveSeconds, SeedingSeconds int64
	// Zero when nothing was seen.
	LastActivityAt, SeenCompleteAt time.Time
}

// Totals is what is known about one torrent over its whole life.
type Totals struct {
	Downloaded, Uploaded          int64
	ActiveSeconds, SeedingSeconds int64
	// nil: not seen since CountedSince.
	LastActivityAt, SeenCompleteAt *time.Time
	// CountedSince is when counting began; the torrent may be older.
	CountedSince time.Time
}

// Store reads and writes torrent_totals.
type Store struct{ db *sql.DB }

// New wraps the shared pool.
func New(db *sql.DB) (*Store, error) {
	if db == nil {
		return nil, ErrInvalid
	}
	return &Store{db: db}, nil
}

// qAdd adds the deltas of many torrents in one statement.
//   - Only torrents some download row refers to are kept: a torrent that was
//     merely streamed (maybe incognito) or probed must leave no trace.
//   - Bytes of two nodes add up; their seconds overlap, so a write never adds
//     more time than passed since the previous one.
//   - The ORDER BY gives concurrent writers one lock order.
//   - LEAST ignores NULL and would turn "never" into now, hence the CASEs.
const qAdd = `INSERT INTO torrent_totals AS t (info_hash, downloaded, uploaded, active_seconds, seeding_seconds,
   last_activity_at, seen_complete_at, counted_since, updated_at)
 SELECT u.h, u.d, u.u, u.a, u.s,
   CASE WHEN u.la IS NOT NULL THEN LEAST(u.la, clock_timestamp()) END,
   CASE WHEN u.sc IS NOT NULL THEN LEAST(u.sc, clock_timestamp()) END,
   clock_timestamp() - make_interval(secs => u.a), clock_timestamp()
 FROM unnest($1::text[], $2::bigint[], $3::bigint[], $4::bigint[], $5::bigint[], $6::timestamptz[], $7::timestamptz[])
   AS u(h, d, u, a, s, la, sc)
 WHERE EXISTS (SELECT 1 FROM downloads dl WHERE dl.info_hash = u.h)
 ORDER BY u.h
 ON CONFLICT (info_hash) DO UPDATE SET
   downloaded = t.downloaded + EXCLUDED.downloaded,
   uploaded = t.uploaded + EXCLUDED.uploaded,
   active_seconds = t.active_seconds + LEAST(EXCLUDED.active_seconds,
     GREATEST(CEIL(EXTRACT(EPOCH FROM clock_timestamp() - t.updated_at)), 0)::bigint),
   seeding_seconds = t.seeding_seconds + LEAST(EXCLUDED.seeding_seconds,
     GREATEST(CEIL(EXTRACT(EPOCH FROM clock_timestamp() - t.updated_at)), 0)::bigint),
   last_activity_at = GREATEST(t.last_activity_at, EXCLUDED.last_activity_at),
   seen_complete_at = GREATEST(t.seen_complete_at, EXCLUDED.seen_complete_at),
   updated_at = clock_timestamp()`

// Add adds every delta to its torrent's totals, all or none.
func (s *Store) Add(ctx context.Context, deltas []Delta) error {
	if s == nil {
		return ErrInvalid
	}
	if len(deltas) == 0 {
		return nil
	}
	n := len(deltas)
	hashes, down, up := make([]string, n), make([]int64, n), make([]int64, n)
	active, seeding := make([]int64, n), make([]int64, n)
	activity, complete := make([]*time.Time, n), make([]*time.Time, n)
	for i, d := range deltas {
		hashes[i], down[i], up[i] = d.InfoHash, d.Downloaded, d.Uploaded
		active[i], seeding[i] = d.ActiveSeconds, d.SeedingSeconds
		activity[i], complete[i] = timePtr(d.LastActivityAt), timePtr(d.SeenCompleteAt)
	}
	_, err := s.db.ExecContext(ctx, qAdd, hashes, down, up, active, seeding, activity, complete)
	return err
}

func timePtr(t time.Time) *time.Time {
	if t.IsZero() {
		return nil
	}
	return &t
}

// Get returns the persisted totals of the given torrents in one query; a
// torrent never measured is absent.
func (s *Store) Get(ctx context.Context, hashes []string) (map[string]Totals, error) {
	if s == nil {
		return nil, ErrInvalid
	}
	out := make(map[string]Totals, len(hashes))
	if len(hashes) == 0 {
		return out, nil
	}
	rows, err := s.db.QueryContext(ctx, `SELECT info_hash, downloaded, uploaded, active_seconds, seeding_seconds,
	   last_activity_at, seen_complete_at, counted_since FROM torrent_totals WHERE info_hash = ANY($1::text[])`, hashes)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var h string
		var t Totals
		if err := rows.Scan(&h, &t.Downloaded, &t.Uploaded, &t.ActiveSeconds, &t.SeedingSeconds,
			&t.LastActivityAt, &t.SeenCompleteAt, &t.CountedSince); err != nil {
			return nil, err
		}
		out[h] = t
	}
	return out, rows.Err()
}

// Finished returns which of the given torrents have only finished download
// rows. The engine cannot tell: it knows a torrent is whole, not that the
// files its owner picked are.
func (s *Store) Finished(ctx context.Context, hashes []string) (map[string]bool, error) {
	if s == nil {
		return nil, ErrInvalid
	}
	rows, err := s.db.QueryContext(ctx, `SELECT info_hash FROM downloads
	 WHERE info_hash = ANY($1::text[]) AND archived_at IS NULL
	 GROUP BY info_hash HAVING bool_and(status = 'completed')`, hashes)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[string]bool{}
	for rows.Next() {
		var h string
		if err := rows.Scan(&h); err != nil {
			return nil, err
		}
		out[h] = true
	}
	return out, rows.Err()
}
