// Package privateroots knows which folders of this node's disks hold private
// Drive files: one folder per user, right below each root (migration 0045).
//
// It is the single answer to "may this path be reached by something that does
// not know whose it is?". The local browser opens a root only through a mount
// placed exactly on it and scoped by user; everything else that takes a path
// (download destinations, promotions) refuses it.
package privateroots

import (
	"context"
	"database/sql"
	"log/slog"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"
)

const (
	refreshEvery = 5 * time.Second
	readTimeout  = 4 * time.Second
)

// Set is a set of roots. The zero value holds none. Safe for concurrent use.
type Set struct {
	mu      sync.RWMutex
	roots   []string // as configured and, when it differs, with links resolved
	changed []func()
	every   time.Duration     // between refreshes; 0 is refreshEvery
	real    map[string]string // last known target of each root, kept while its mount is away
	links   links
}

// Default is this process's set, like boundedfs.DriveMounts.
var Default = &Set{}

// OnChange registers fn to run after the roots change.
func (s *Set) OnChange(fn func()) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.changed = append(s.changed, fn)
}

// Replace sets the roots; relative entries are ignored.
func (s *Set) Replace(roots []string) {
	var next []string
	reals := map[string]string{}
	for _, r := range roots {
		if !filepath.IsAbs(r) {
			continue
		}
		r = filepath.Clean(r)
		next = append(next, r)
		if resolved := s.target(r); resolved != "" {
			reals[r] = resolved
			next = append(next, resolved)
		}
	}
	slices.Sort(next)
	next = slices.Compact(next)
	s.mu.Lock()
	same := slices.Equal(next, s.roots)
	s.roots, s.real = next, reals
	hooks := slices.Clone(s.changed)
	s.mu.Unlock()
	if same {
		return
	}
	for _, fn := range hooks {
		fn()
	}
}

// target is where a root leads: as the disk says now, or as it said last. A
// root that was never there is judged by the part of its path that is.
func (s *Set) target(root string) string {
	if resolved, err := s.links.resolve(root); err == nil {
		return resolved
	}
	s.mu.RLock()
	last := s.real[root]
	s.mu.RUnlock()
	if last != "" {
		return last
	}
	resolved, _ := s.links.follow(root)
	return resolved
}

// Empty reports that nothing is private.
func (s *Set) Empty() bool {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return len(s.roots) == 0
}

// Is reports whether path is itself a root.
func (s *Set) Is(path string) bool {
	path = filepath.Clean(path)
	s.mu.RLock()
	defer s.mu.RUnlock()
	return slices.Contains(s.roots, path)
}

// Holds reports whether path is a root or below one. Lexical: it never touches
// the disk.
func (s *Set) Holds(path string) bool {
	_, ok := s.Folder(path)
	return ok
}

// Folder returns the user folder path lies in ("" for the root itself); ok is
// false when path is not private.
func (s *Set) Folder(path string) (folder string, ok bool) {
	path = filepath.Clean(path)
	s.mu.RLock()
	defer s.mu.RUnlock()
	longest := -1
	for _, r := range s.roots {
		if within(r, path) && len(r) > longest {
			longest = len(r)
			rest := strings.TrimPrefix(strings.TrimPrefix(path, r), "/")
			folder, _, _ = strings.Cut(rest, "/")
		}
	}
	return folder, longest >= 0
}

// Reaches is Holds for a path about to be read or written: it also follows the
// links of the deepest part of path that exists. An error means nobody could
// tell, and must read as a refusal.
func (s *Set) Reaches(path string) (bool, error) {
	if s.Holds(path) {
		return true, nil
	}
	if s.Empty() {
		return false, nil
	}
	resolved, err := s.links.follow(path)
	if err != nil {
		return false, err
	}
	return s.Holds(resolved), nil
}

// Stays reports whether a private path is, once its links are followed, still
// in the same user's folder.
func (s *Set) Stays(path string) (bool, error) {
	folder, ok := s.Folder(path)
	if !ok || folder == "" {
		return ok, nil
	}
	resolved, err := s.links.follow(path)
	if err != nil {
		return false, err
	}
	now, ok := s.Folder(resolved)
	return ok && now == folder, nil
}

// Above reports whether a root lies strictly below path: moving or deleting
// path would take everyone's private files with it.
func (s *Set) Above(path string) bool {
	if s.Empty() {
		return false
	}
	path = filepath.Clean(path)
	if s.above(path) {
		return true
	}
	resolved, err := s.links.resolve(path)
	if os.IsNotExist(err) {
		resolved, err = s.links.follow(path)
	}
	return err != nil || s.above(resolved)
}

func (s *Set) above(path string) bool {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return slices.ContainsFunc(s.roots, func(r string) bool { return r != path && within(path, r) })
}

// SkipRoot keeps recursive walks out of private roots even through a mount
// alias. Descendants reached through their own user-scoped mount stay visible.
func (s *Set) SkipRoot(path string) bool {
	if s.Empty() {
		return false
	}
	if s.Is(path) {
		return true
	}
	resolved, err := s.links.resolve(path)
	return err != nil || s.Is(resolved)
}

func within(dir, path string) bool {
	return path == dir || strings.HasPrefix(path, strings.TrimSuffix(dir, "/")+"/")
}

// Load reads the roots from the database.
func (s *Set) Load(ctx context.Context, db *sql.DB) error {
	ctx, cancel := context.WithTimeout(ctx, readTimeout)
	defer cancel()
	rows, err := db.QueryContext(ctx, `SELECT DISTINCT path FROM publication_private_roots`)
	if err != nil {
		return err
	}
	defer func() { _ = rows.Close() }()
	var roots []string
	for rows.Next() {
		var p string
		if err := rows.Scan(&p); err != nil {
			return err
		}
		roots = append(roots, p)
	}
	if err := rows.Err(); err != nil {
		return err
	}
	s.Replace(roots)
	return nil
}

// Start loads the roots and keeps them fresh until ctx ends. While the first
// read has not succeeded every path is private: a node that cannot tell serves
// no local file. A later failure keeps the last answer.
func (s *Set) Start(ctx context.Context, db *sql.DB) {
	if err := s.Load(ctx, db); err != nil {
		slog.Error("private Drive folders: could not be read; local files stay closed until they are", "err", err)
		s.Replace([]string{"/"})
	}
	every := s.every
	if every == 0 {
		every = refreshEvery
	}
	go func() {
		t := time.NewTicker(every)
		defer t.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-t.C:
			}
			if err := s.Load(ctx, db); err != nil && ctx.Err() == nil {
				slog.Warn("private Drive folders: refresh failed", "err", err)
			}
		}
	}()
}
