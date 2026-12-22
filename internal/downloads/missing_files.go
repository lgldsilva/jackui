package downloads

import (
	"context"
	"sync"
)

// missingStrikes is how many sweeps in a row must find a file gone before it is
// reported missing.
const missingStrikes = 2

// completedPath is one completed row as the missing-files sweep needs it.
type completedPath struct {
	id   int
	path string
}

// missingFiles is the in-memory result of the missing-files sweep. The zero
// value is empty and ready. A strike belongs to a (row, path) pair, so a row
// whose file moved elsewhere starts clean.
type missingFiles struct {
	mu      sync.RWMutex
	strikes map[int]missStrike
}

type missStrike struct {
	path string
	n    int
}

// record stores one sweep's verdict and reports whether the file just became
// missing. Any answer but "gone" forgets the row: the sweeps must agree.
func (m *missingFiles) record(row completedPath, gone bool) bool {
	m.mu.Lock()
	defer m.mu.Unlock()
	if !gone {
		delete(m.strikes, row.id)
		return false
	}
	if m.strikes == nil {
		m.strikes = make(map[int]missStrike)
	}
	s := m.strikes[row.id]
	if s.path != row.path {
		s = missStrike{path: row.path}
	}
	s.n++
	m.strikes[row.id] = s
	return s.n == missingStrikes
}

func (m *missingFiles) has(row completedPath) bool {
	m.mu.RLock()
	defer m.mu.RUnlock()
	s, ok := m.strikes[row.id]
	return ok && s.path == row.path && s.n >= missingStrikes
}

// split drops the strikes of rows that left the table (or changed path) and
// separates the rows with a strike from the others.
func (m *missingFiles) split(rows []completedPath) (suspects, healthy []completedPath) {
	m.mu.Lock()
	defer m.mu.Unlock()
	kept := make(map[int]missStrike, len(m.strikes))
	for _, r := range rows {
		if s, ok := m.strikes[r.id]; ok && s.path == r.path {
			kept[r.id] = s
			suspects = append(suspects, r)
			continue
		}
		healthy = append(healthy, r)
	}
	m.strikes = kept
	return suspects, healthy
}

// FileMissing reports whether the background sweep found the file of a
// completed row gone. In memory only: always false on a node that runs no
// downloads worker, and until two sweeps after a restart.
func (s *Store) FileMissing(d Download) bool {
	if s == nil || d.Status != StatusCompleted || d.Archived() {
		return false
	}
	return s.missing.has(completedPath{id: d.ID, path: d.FilePath})
}

// listCompletedPaths returns the completed, non-archived rows (any owner) that
// have a path, by id.
func (s *Store) listCompletedPaths(ctx context.Context) ([]completedPath, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT id, file_path FROM downloads
		WHERE status = ? AND archived_at IS NULL AND file_path <> '' ORDER BY id`, StatusCompleted)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	var out []completedPath
	for rows.Next() {
		var r completedPath
		if err := rows.Scan(&r.id, &r.path); err != nil {
			return nil, err
		}
		out = append(out, r)
	}
	return out, rows.Err()
}
