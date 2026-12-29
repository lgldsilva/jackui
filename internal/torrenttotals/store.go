// Package torrenttotals keeps what the torrent engine forgets: the bytes a
// torrent moved, the time it ran and when it was last active, across restarts,
// for as long as some download row refers to it. The engine counts from 0 each time a torrent is opened; the
// Recorder samples it and adds the differences to torrent_totals (migration
// 0042).
package torrenttotals

import (
	"context"
	"database/sql"
	"encoding/json"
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
	// Since is when this measurement began and RowSince the Row.Since it was
	// made under, both on the database's clock.
	Since, RowSince time.Time
}

// Row is what the download rows of one torrent, whoever owns them, tell.
type Row struct {
	Since time.Time     // when the oldest one was created
	Age   time.Duration // how long ago that was, by the database's clock
	// Totals are shared per hash. One owner's fully finished selection
	// suffices; the smallest one sets the threshold for held bytes.
	Finished      bool
	SelectedBytes int64
	Selections    [][]int // file indexes per finished owner
}

// Totals is what is known about one torrent since it was first downloaded here.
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

// rowsOf… select the download rows of one torrent. Hashes are stored in
// lower case, but not those from before that rule. Naming both spellings
// rather than calling lower(info_hash) keeps idx_dl_hash_file usable.
const (
	rowsOfDelta = `FROM downloads dl WHERE dl.info_hash IN (u.h, upper(u.h))`
	// joinRows does the same for every hash of $1 at once, grouped by u.h: with a
	// few huge packs that is one pass over downloads, not one per torrent.
	joinRows = `FROM unnest($1::text[]) AS u(h)
   CROSS JOIN LATERAL (VALUES (u.h), (upper(u.h))) AS s(spelling)
   JOIN downloads dl ON dl.info_hash = s.spelling
 GROUP BY u.h`
	rowsOfTotal = `FROM downloads dl WHERE dl.info_hash IN (t.info_hash, upper(t.info_hash))`
	// current is false for totals that began before the oldest download row
	// there is now: their first download is gone, and they start over. That is
	// so also when other rows of the torrent remain: a user alone with a pack who
	// removes its oldest file loses the pack's totals. Kept, they would tell the
	// users who remain what others did before them.
	current = `EXISTS (SELECT 1 ` + rowsOfTotal + ` AND dl.created_at <= t.counted_since)`

	qPurge = `DELETE FROM torrent_totals t WHERE NOT ` + current
)

// qAdd adds the deltas of many torrents in one statement.
//   - Only what was measured under a download row that is still there is kept: a
//     torrent that was merely streamed (maybe incognito) or probed must leave no
//     trace, and one deleted and added again starts over.
//   - Bytes of two nodes add up; their seconds overlap, so a write never adds
//     more time than passed since the previous one that had time of that kind.
//   - The ORDER BY gives concurrent writers one lock order.
//   - LEAST ignores NULL and would turn "never" into now, hence the CASEs.
const qAdd = `INSERT INTO torrent_totals AS t (info_hash, downloaded, uploaded, active_seconds, seeding_seconds,
   last_activity_at, seen_complete_at, counted_since, active_at, seeding_at)
 SELECT u.h, u.d, u.u, u.a, u.s,
   CASE WHEN u.la IS NOT NULL THEN LEAST(u.la, clock_timestamp()) END,
   CASE WHEN u.sc IS NOT NULL THEN LEAST(u.sc, clock_timestamp()) END,
   GREATEST(LEAST(u.since, clock_timestamp()), r.since),
   CASE WHEN u.a > 0 THEN clock_timestamp() ELSE GREATEST(LEAST(u.since, clock_timestamp()), r.since) END,
   CASE WHEN u.s > 0 THEN clock_timestamp() ELSE GREATEST(LEAST(u.since, clock_timestamp()), r.since) END
 FROM unnest($1::text[], $2::bigint[], $3::bigint[], $4::bigint[], $5::bigint[], $6::timestamptz[], $7::timestamptz[],
     $8::timestamptz[], $9::timestamptz[]) AS u(h, d, u, a, s, la, sc, since, row_since)
   JOIN (SELECT u.h, min(dl.created_at) AS since ` + joinRows + `) r ON r.h = u.h
 WHERE r.since <= u.row_since
 ORDER BY u.h
 ON CONFLICT (info_hash) DO UPDATE SET
   downloaded = t.downloaded + EXCLUDED.downloaded,
   uploaded = t.uploaded + EXCLUDED.uploaded,
   active_seconds = t.active_seconds + LEAST(EXCLUDED.active_seconds,
     GREATEST(CEIL(EXTRACT(EPOCH FROM clock_timestamp() - t.active_at)), 0)::bigint),
   seeding_seconds = t.seeding_seconds + LEAST(EXCLUDED.seeding_seconds,
     GREATEST(CEIL(EXTRACT(EPOCH FROM clock_timestamp() - t.seeding_at)), 0)::bigint),
   active_at = CASE WHEN EXCLUDED.active_seconds > 0 THEN clock_timestamp() ELSE t.active_at END,
   seeding_at = CASE WHEN EXCLUDED.seeding_seconds > 0 THEN clock_timestamp() ELSE t.seeding_at END,
   last_activity_at = GREATEST(t.last_activity_at, EXCLUDED.last_activity_at),
   seen_complete_at = GREATEST(t.seen_complete_at, EXCLUDED.seen_complete_at),
   counted_since = LEAST(t.counted_since, EXCLUDED.counted_since)`

// Add drops the totals whose downloads are gone, then adds every delta to its
// torrent's totals, all or none.
func (s *Store) Add(ctx context.Context, deltas []Delta) error {
	if s == nil {
		return ErrInvalid
	}
	if _, err := s.db.ExecContext(ctx, qPurge); err != nil || len(deltas) == 0 { // NOSONAR: go:S2077 — compile-time constant query, every value is a bind parameter
		return err
	}
	n := len(deltas)
	hashes, down, up := make([]string, n), make([]int64, n), make([]int64, n)
	active, seeding := make([]int64, n), make([]int64, n)
	activity, complete := make([]*time.Time, n), make([]*time.Time, n)
	since, rowSince := make([]time.Time, n), make([]time.Time, n)
	for i, d := range deltas {
		hashes[i], down[i], up[i] = d.InfoHash, d.Downloaded, d.Uploaded
		active[i], seeding[i] = d.ActiveSeconds, d.SeedingSeconds
		activity[i], complete[i] = timePtr(d.LastActivityAt), timePtr(d.SeenCompleteAt)
		since[i], rowSince[i] = d.Since, d.RowSince
	}
	_, err := s.db.ExecContext(ctx, qAdd, hashes, down, up, active, seeding, activity, complete, since, rowSince) // NOSONAR: go:S2077 — compile-time constant query, every value is a bind parameter
	return err
}

func timePtr(t time.Time) *time.Time {
	if t.IsZero() {
		return nil
	}
	return &t
}

// Asked is one user's view of one torrent (lowercase hex).
type Asked struct {
	UserID   int
	InfoHash string
}

// Stored is what the database knows about an Asked.
type Stored struct {
	Totals
	Written bool // false: there are no totals yet
	// When the torrent's oldest download row was created, and that user's.
	Oldest, First time.Time
}

const qGet = `SELECT u.id, u.h, r.oldest, r.first, t.info_hash IS NOT NULL,
   COALESCE(t.downloaded, 0), COALESCE(t.uploaded, 0), COALESCE(t.active_seconds, 0), COALESCE(t.seeding_seconds, 0),
   t.last_activity_at, t.seen_complete_at, COALESCE(t.counted_since, r.oldest)
 FROM unnest($1::bigint[], $2::text[]) AS u(id, h)
   CROSS JOIN LATERAL (SELECT min(dl.created_at) AS oldest, min(dl.created_at) FILTER (WHERE dl.user_id = u.id) AS first
     ` + rowsOfDelta + `) r
   LEFT JOIN torrent_totals t ON t.info_hash = u.h AND t.counted_since >= r.oldest
 WHERE r.first IS NOT NULL`

// Get answers many questions in one query. A torrent its user has no download
// row of is absent.
func (s *Store) Get(ctx context.Context, asked []Asked) (map[Asked]Stored, error) {
	if s == nil {
		return nil, ErrInvalid
	}
	out := make(map[Asked]Stored, len(asked))
	if len(asked) == 0 {
		return out, nil
	}
	users, hashes := make([]int64, len(asked)), make([]string, len(asked))
	for i, a := range asked {
		users[i], hashes[i] = int64(a.UserID), a.InfoHash
	}
	rows, err := s.db.QueryContext(ctx, qGet, users, hashes) // NOSONAR: go:S2077 — compile-time constant query, every value is a bind parameter
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var a Asked
		var t Stored
		if err := rows.Scan(&a.UserID, &a.InfoHash, &t.Oldest, &t.First, &t.Written,
			&t.Downloaded, &t.Uploaded, &t.ActiveSeconds, &t.SeedingSeconds,
			&t.LastActivityAt, &t.SeenCompleteAt, &t.CountedSince); err != nil {
			return nil, err
		}
		out[a] = t
	}
	return out, rows.Err()
}

// Group by file first: repeated hashes and identical upper/lower spellings
// must not multiply file sizes. Archived rows still establish the oldest row.
const qRows = `WITH files AS (
 SELECT u.h, dl.user_id, dl.file_index, min(dl.created_at) AS born,
   bool_and(dl.status = 'completed') FILTER (WHERE dl.archived_at IS NULL) AS done,
   max(dl.file_size) FILTER (WHERE dl.archived_at IS NULL) AS size
 ` + joinRows + `, dl.user_id, dl.file_index
), owners AS (
 SELECT h, min(born) AS born, bool_and(done) AS finished, sum(size) AS selected,
   array_agg(file_index ORDER BY file_index) FILTER (WHERE done) AS files
 FROM files GROUP BY h, user_id
)
 SELECT h, min(born), EXTRACT(EPOCH FROM clock_timestamp() - min(born))::float8,
   COALESCE(bool_or(finished), false),
   COALESCE(min(selected) FILTER (WHERE finished AND selected > 0), 0)::bigint,
   COALESCE(json_agg(files) FILTER (WHERE finished AND selected > 0), '[]'::json)
 FROM owners GROUP BY h`

// Rows returns the Row of each given torrent that has a download row.
func (s *Store) Rows(ctx context.Context, hashes []string) (map[string]Row, error) {
	if s == nil {
		return nil, ErrInvalid
	}
	rows, err := s.db.QueryContext(ctx, qRows, hashes) // NOSONAR: go:S2077 — compile-time constant query, every value is a bind parameter
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := make(map[string]Row, len(hashes))
	for rows.Next() {
		var h string
		var r Row
		var age float64
		var selections []byte
		if err := rows.Scan(&h, &r.Since, &age, &r.Finished, &r.SelectedBytes, &selections); err != nil {
			return nil, err
		}
		if err := json.Unmarshal(selections, &r.Selections); err != nil {
			return nil, err
		}
		r.Age = time.Duration(age * float64(time.Second))
		out[h] = r
	}
	return out, rows.Err()
}
