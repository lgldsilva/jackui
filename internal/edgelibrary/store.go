// Package edgelibrary lets an edge node serve a mount it has itself (a
// read-only Google Drive mount) instead of relaying it to the primary.
//
// The primary stays the only authority on who may see such a mount: it
// publishes the audience in PostgreSQL (Store) and the edge applies what it
// reads there (Node), never its own config file.
package edgelibrary

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
)

// ErrInvalid is a store used without a database.
var ErrInvalid = errors.New("edge library store is not available")

// Library is one mount as the primary publishes it.
type Library struct {
	Name, LibraryID, Path   string
	AllowedUsers            []string
	Restricted, UserSubpath bool
	// MountKey is the key the primary stores this mount's folder rules under.
	// Empty when it could not read the mount: the last known key is kept, so a
	// hung mount on the primary does not take the edge's down with it.
	MountKey string
}

const (
	qDelete = `DELETE FROM edge_libraries WHERE NOT (name = ANY($1))`
	// The WHERE keeps an unchanged library from writing a row every minute.
	qUpsert = `INSERT INTO edge_libraries AS e
	(name, library_id, path, allowed_users, restricted, user_subpath, mount_key)
VALUES ($1, $2, $3, $4::jsonb, $5, $6, $7)
ON CONFLICT (name) DO UPDATE SET library_id = EXCLUDED.library_id, path = EXCLUDED.path,
	allowed_users = EXCLUDED.allowed_users, restricted = EXCLUDED.restricted,
	user_subpath = EXCLUDED.user_subpath, updated_at = now(),
	mount_key = CASE WHEN EXCLUDED.mount_key = '' AND e.path = EXCLUDED.path THEN e.mount_key ELSE EXCLUDED.mount_key END
WHERE (e.library_id, e.path, e.allowed_users, e.restricted, e.user_subpath)
	IS DISTINCT FROM (EXCLUDED.library_id, EXCLUDED.path, EXCLUDED.allowed_users, EXCLUDED.restricted, EXCLUDED.user_subpath)
	OR (EXCLUDED.mount_key <> '' AND e.mount_key <> EXCLUDED.mount_key)`
	qList = `SELECT name, library_id, path, allowed_users, restricted, user_subpath, mount_key
FROM edge_libraries ORDER BY name`
)

// Store reads and writes the published libraries.
type Store struct{ db *sql.DB }

// NewStore wraps the shared pool.
func NewStore(db *sql.DB) (*Store, error) {
	if db == nil {
		return nil, ErrInvalid
	}
	return &Store{db: db}, nil
}

// Replace publishes libs as the whole set: a mount left out is withdrawn.
func (s *Store) Replace(ctx context.Context, libs []Library) error {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()
	names := make([]string, 0, len(libs))
	for _, l := range libs {
		names = append(names, l.Name)
	}
	if _, err := tx.ExecContext(ctx, qDelete, names); err != nil {
		return fmt.Errorf("withdraw edge libraries: %w", err)
	}
	for _, l := range libs {
		users, err := json.Marshal(append([]string{}, l.AllowedUsers...))
		if err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, qUpsert, l.Name, l.LibraryID, l.Path, string(users),
			l.Restricted, l.UserSubpath, l.MountKey); err != nil {
			return fmt.Errorf("publish edge library: %w", err)
		}
	}
	return tx.Commit()
}

// List returns every published library.
func (s *Store) List(ctx context.Context) ([]Library, error) {
	rows, err := s.db.QueryContext(ctx, qList)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	var out []Library
	for rows.Next() {
		var l Library
		var users []byte
		if err := rows.Scan(&l.Name, &l.LibraryID, &l.Path, &users, &l.Restricted, &l.UserSubpath, &l.MountKey); err != nil {
			return nil, err
		}
		if err := json.Unmarshal(users, &l.AllowedUsers); err != nil {
			return nil, fmt.Errorf("edge library audience: %w", err)
		}
		out = append(out, l)
	}
	return out, rows.Err()
}
