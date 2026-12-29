package downloads

import (
	"context"
	"database/sql"
	"path/filepath"
	"slices"
	"strings"

	"github.com/lgldsilva/jackui/internal/dbutil"
)

// ListMaxResults caps list endpoints so a multi-file pack cannot return unbounded
// rows to the UI poll (778-file torrent = 778 JSON objects every 2s).
const ListMaxResults = 5000

const listLimitClause = " LIMIT 5000"

// Reads / listings of the downloads store — extracted from store.go.
// List returns all downloads for the user, newest first.
func (s *Store) List(ctx context.Context, userID int) ([]Download, error) {
	rows, err := s.db.QueryContext(ctx, dlSelect+"WHERE user_id=? ORDER BY created_at DESC"+listLimitClause, userID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	return scanSlice(rows)
}

// ListFiltered returns downloads for the user filtered by optional criteria.
// Empty filters are ignored. Sort is "created_at" (default), "name", "size", "progress".
func (s *Store) ListFiltered(ctx context.Context, f ListFilter) ([]Download, error) {
	q := "WHERE user_id=?"
	args := []any{f.UserID}
	if f.Status != "" {
		q += " AND status=?"
		args = append(args, f.Status)
	}
	if f.Tracker != "" {
		q += " AND tracker=?"
		args = append(args, f.Tracker)
	}
	if f.Category != "" {
		q += " AND category=?"
		args = append(args, f.Category)
	}
	if f.Search != "" {
		q += " AND (name LIKE ? OR file_path LIKE ?)"
		s := "%" + f.Search + "%"
		args = append(args, s, s)
	}
	order := "created_at"
	switch f.SortCol {
	case "name":
		order = "name"
	case "size":
		order = "file_size"
	case "progress":
		order = "bytes_downloaded"
	case "status":
		order = "status"
	case "tracker":
		order = "tracker"
	case "category":
		order = "category"
	}
	dir := "DESC"
	if f.SortDir == "asc" {
		dir = "ASC"
	}
	rows, err := s.db.QueryContext(ctx, dlSelect+q+" ORDER BY "+order+" "+dir+listLimitClause, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	return scanSlice(rows)
}

// ListActive returns every download in `downloading` status across all users,
// archived rows excepted (inactive until unarchived). The worker uses this to
// schedule downloads each tick: an archived row leaves the set like a paused
// one, so the tick untracks it and drops its torrent.
func (s *Store) ListActive(ctx context.Context) ([]Download, error) {
	rows, err := s.db.QueryContext(ctx, dlSelect+"WHERE status=? AND archived_at IS NULL ORDER BY id", StatusDownloading)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	return scanSlice(rows)
}

// ListMoving returns every download in `moving` status across all users. The
// tick's stuck-move sweep uses it: a row wedged in `moving` (a crash between
// the status flip and the transfer submission, or a boot rescue that missed)
// never appears in ListActive, so without this query no tick would look at it
// again.
func (s *Store) ListMoving(ctx context.Context) ([]Download, error) {
	rows, err := s.db.QueryContext(ctx, dlSelect+"WHERE status=? ORDER BY id", StatusMoving)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	return scanSlice(rows)
}

// WantedRowsByHash returns every row of one (user, info_hash) that still WANTS
// the torrent's data — status `downloading` or `queued`, not archived (an
// archived sibling is inactive like a paused one and resumes on its own). The aggregate-by-torrent
// completion check uses this to avoid finalizing a torrent while a sibling file
// is still queued (not yet promoted/downloaded): the tick groups only the active
// (downloading) rows, so a queued sibling is invisible to GroupRows and would
// otherwise let the move fire with a file missing. info_hash must be non-empty
// (a hashless pre-metadata row has no siblings to speak of).
func (s *Store) WantedRowsByHash(ctx context.Context, userID int, infoHash string) ([]Download, error) {
	if s == nil || infoHash == "" {
		return nil, nil
	}
	lower, upper := hashSpellings(infoHash)
	rows, err := s.db.QueryContext(ctx, dlSelect+"WHERE user_id=? AND info_hash IN (?, ?) AND status IN (?, ?) AND archived_at IS NULL",
		userID, lower, upper, StatusDownloading, StatusQueued)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	return scanSlice(rows)
}

// ListAll returns every download — used by the streamer to compute the
// "protected from eviction" set on startup (any non-final entry should keep
// its torrent data on disk).
func (s *Store) ListAll(ctx context.Context) ([]Download, error) {
	rows, err := s.db.QueryContext(ctx, dlSelect+"ORDER BY id")
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	return scanSlice(rows)
}

// ListAllStrict is ListAll for callers about to destroy data: a row it cannot
// read is an error, not a gap in the list.
func (s *Store) ListAllStrict(ctx context.Context) ([]Download, error) {
	return listStrict(ctx, dbutil.ReaderFrom(ctx, s.db), "ORDER BY id")
}

// ListTouching returns the rows that may concern the data of ds since a snapshot
// whose highest id was lastID: newer rows, links (an old row can adopt an
// alias of the same inode), rows of the same torrents, and rows
// at, under, above or headed for their paths. One pass over the table for all.
func (s *Store) ListTouching(ctx context.Context, lastID int, ds ...Download) ([]Download, error) {
	if len(ds) == 0 {
		return nil, nil
	}
	hashes, names, below := []string{}, []string{}, []string{}
	for _, d := range ds {
		lower, upper := hashSpellings(d.InfoHash)
		hashes = append(hashes, lower, upper)
		for _, path := range []string{d.FilePath, d.CompletionDest} {
			if path != "" {
				path = filepath.Clean(path)
				names, below = append(names, withParents(path)...), append(below, strings.TrimSuffix(path, "/")+"/")
			}
		}
	}
	distinct := func(list []string) []string { slices.Sort(list); return slices.Compact(list) }
	names, below = distinct(names), distinct(below)
	return listStrict(ctx, dbutil.ReaderFrom(ctx, s.db), `WHERE id > ? OR linked=1 OR info_hash = ANY(?)
		OR rtrim(file_path, '/') = ANY(?) OR rtrim(completion_dest, '/') = ANY(?)
		OR EXISTS (SELECT 1 FROM unnest(?::text[]) dir WHERE starts_with(file_path, dir) OR starts_with(completion_dest, dir))`,
		lastID, distinct(hashes), names, names, below)
}

// withParents returns path and the folders above it, "/" left out: nobody keeps
// downloads there.
func withParents(path string) (out []string) {
	for ; path != filepath.Dir(path); path = filepath.Dir(path) {
		out = append(out, path)
	}
	return out
}

func listStrict(ctx context.Context, x queryer, where string, args ...any) ([]Download, error) {
	return queryStrict(ctx, x, dlSelect+where, args...)
}

func queryStrict(ctx context.Context, x queryer, query string, args ...any) ([]Download, error) {
	rows, err := x.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Download
	for rows.Next() {
		d, err := scanRows(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, *d)
	}
	return out, rows.Err()
}

// ListFilteredAll returns downloads across ALL users, filtered by optional
// criteria. Used by admin listing. Empty filters are ignored.
func (s *Store) ListFilteredAll(ctx context.Context, f ListFilter) ([]Download, error) {
	q := "WHERE 1=1"
	args := []any{}
	if f.Status != "" {
		q += " AND status=?"
		args = append(args, f.Status)
	}
	if f.Tracker != "" {
		q += " AND tracker=?"
		args = append(args, f.Tracker)
	}
	if f.Category != "" {
		q += " AND category=?"
		args = append(args, f.Category)
	}
	if f.UserIDFilter != "" {
		q += " AND user_id=?"
		args = append(args, f.UserIDFilter)
	}
	if f.Search != "" {
		q += " AND (name LIKE ? OR file_path LIKE ?)"
		s := "%" + f.Search + "%"
		args = append(args, s, s)
	}
	order := "created_at"
	switch f.SortCol {
	case "name":
		order = "name"
	case "size":
		order = "file_size"
	case "progress":
		order = "bytes_downloaded"
	case "status":
		order = "status"
	case "tracker":
		order = "tracker"
	case "category":
		order = "category"
	case "user_id", "username":
		order = "user_id"
	}
	dir := "DESC"
	if f.SortDir == "asc" {
		dir = "ASC"
	}
	rows, err := s.db.QueryContext(ctx, dlSelect+q+" ORDER BY "+order+" "+dir+listLimitClause, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	return scanSlice(rows)
}

// DistinctUsers returns all distinct user_ids that have downloads.
func (s *Store) DistinctUsers(ctx context.Context) ([]int, error) {
	rows, err := s.db.QueryContext(ctx, "SELECT DISTINCT user_id FROM downloads ORDER BY user_id")
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []int
	for rows.Next() {
		var uid int
		if rows.Scan(&uid) == nil {
			out = append(out, uid)
		}
	}
	return out, rows.Err()
}

// DistinctTrackers returns all distinct tracker values for the user.
func (s *Store) DistinctTrackers(ctx context.Context, userID int) ([]string, error) {
	rows, err := s.db.QueryContext(ctx, "SELECT DISTINCT tracker FROM downloads WHERE user_id=? AND tracker!='' ORDER BY tracker", userID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []string
	for rows.Next() {
		var v string
		if rows.Scan(&v) == nil {
			out = append(out, v)
		}
	}
	return out, rows.Err()
}

// DistinctCategories returns all distinct category values for the user.
func (s *Store) DistinctCategories(ctx context.Context, userID int) ([]string, error) {
	rows, err := s.db.QueryContext(ctx, "SELECT DISTINCT category FROM downloads WHERE user_id=? AND category!='' ORDER BY category", userID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []string
	for rows.Next() {
		var v string
		if rows.Scan(&v) == nil {
			out = append(out, v)
		}
	}
	return out, rows.Err()
}

func scanSlice(rows *sql.Rows) ([]Download, error) {
	// Pre-allocates for the typical poll case (tens–thousands of rows) and scans
	// straight into the slice element (scanGenericInto): eliminates the
	// `&Download{}` per row plus the growing-append copy. A 5000-row pack
	// (~400 B/row) used to reallocate the slice ~13 times, copying ~2 MB.
	out := make([]Download, 0, 256)
	for rows.Next() {
		out = append(out, Download{}) // zero slot: grows capacity, no extra heap alloc
		if err := scanGenericInto(rows, &out[len(out)-1]); err != nil {
			out = out[:len(out)-1]
			continue // unreadable row: skip (same behavior as before)
		}
	}
	return out, rows.Err()
}

// HasLiveRow tells whether anybody has a row of the torrent that is not archived.
func (s *Store) HasLiveRow(ctx context.Context, infoHash string) (bool, error) {
	var found bool
	lower, upper := hashSpellings(infoHash)
	err := s.db.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM downloads WHERE info_hash IN (?, ?) AND archived_at IS NULL)`, lower, upper).Scan(&found)
	return found, err
}

const sqlHashOwners = `SELECT DISTINCT user_id FROM downloads WHERE info_hash IN (?, ?)`

// HashOwnerIDs returns the set of users holding ANY download row (any status)
// for infoHash — the owners allowed to control that torrent's swarm state.
func (s *Store) HashOwnerIDs(ctx context.Context, infoHash string) (map[int]bool, error) {
	owners := map[int]bool{}
	if s == nil || infoHash == "" {
		return owners, nil
	}
	lower, upper := hashSpellings(infoHash)
	rows, err := s.db.QueryContext(ctx, sqlHashOwners, lower, upper)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var id int
		if err := rows.Scan(&id); err != nil {
			return nil, err
		}
		owners[id] = true
	}
	return owners, rows.Err()
}
