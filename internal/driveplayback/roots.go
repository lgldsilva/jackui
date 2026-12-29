package driveplayback

import (
	"context"
	"database/sql"
	"path/filepath"
	"strings"
	"sync"

	"github.com/lgldsilva/jackui/internal/dbutil"
)

// destination is a Drive destination and where it is mounted ("" = nowhere).
type destination struct{ account, logical, root string }

// driveRoots is every path known to be Drive's since the process started. It
// never forgets: a torrent handle outlives the seed it was opened for and even
// its destination. Nothing else counts as Drive, so a torrent on a NAS is left
// alone.
type driveRoots struct {
	mu     sync.RWMutex
	roots  map[string]bool
	files  map[string]bool // seeded files outside every root
	loaded bool
}

const (
	sqlDestinations = `SELECT account_id, logical_id, seed_path FROM publication_drive_destinations`
	sqlSeededPaths  = `SELECT DISTINCT file_path FROM downloads WHERE keep_seeding AND file_path <> ''`
)

// learn reads the destinations and every seeded file.
func (d *driveRoots) learn(ctx context.Context, db *sql.DB) error {
	if _, err := d.destinations(ctx, db); err != nil {
		return err
	}
	paths, err := queryAll(ctx, db, sqlSeededPaths, func(r *sql.Rows) (p string, err error) { return p, r.Scan(&p) })
	if err != nil {
		return err
	}
	d.addFiles(paths...)
	d.mu.Lock()
	d.loaded = true
	d.mu.Unlock()
	return nil
}

// destinations reads the current ones, and remembers where they are mounted.
func (d *driveRoots) destinations(ctx context.Context, db *sql.DB) ([]destination, error) {
	out, err := queryAll(ctx, db, sqlDestinations, func(r *sql.Rows) (x destination, err error) {
		return x, r.Scan(&x.account, &x.logical, &x.root)
	})
	if err != nil {
		return nil, err
	}
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.roots == nil {
		d.roots, d.files = map[string]bool{}, map[string]bool{}
	}
	for _, x := range out {
		if x.root != "" {
			d.roots[filepath.Clean(x.root)] = true
		}
	}
	return out, nil
}

func (d *driveRoots) addFiles(paths ...string) {
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.files == nil {
		d.roots, d.files = map[string]bool{}, map[string]bool{}
	}
	for _, p := range paths {
		if p = filepath.Clean(p); !d.under(p) {
			d.files[p] = true
		}
	}
}

func (d *driveRoots) ready() bool {
	d.mu.RLock()
	defer d.mu.RUnlock()
	return d.loaded
}

func (d *driveRoots) holds(path string) bool {
	path = filepath.Clean(path)
	d.mu.RLock()
	defer d.mu.RUnlock()
	return d.files[path] || d.under(path)
}

// under walks up from path; the caller holds the lock.
func (d *driveRoots) under(path string) bool {
	for {
		if d.roots[path] {
			return true
		}
		up := filepath.Dir(path)
		if up == path {
			return false
		}
		path = up
	}
}

// within reports whether path is root or below it.
func within(root, path string) bool {
	if root == "" {
		return false
	}
	rel, err := filepath.Rel(filepath.Clean(root), filepath.Clean(path))
	return err == nil && rel != ".." && !strings.HasPrefix(rel, "../")
}

// closest keeps the destinations with the deepest mount that holds path.
func closest(all []destination, path string) []destination {
	var out []destination
	depth := 0
	for _, d := range all {
		if !within(d.root, path) {
			continue
		}
		n := len(filepath.Clean(d.root))
		if n > depth {
			out, depth = nil, n
		}
		if n == depth {
			out = append(out, d)
		}
	}
	return out
}

func queryAll[T any](ctx context.Context, db dbutil.Reader, query string, scan func(*sql.Rows) (T, error), args ...any) ([]T, error) {
	rows, err := db.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	var out []T
	for rows.Next() {
		v, err := scan(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, v)
	}
	return out, rows.Err()
}
