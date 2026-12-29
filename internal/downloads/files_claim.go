package downloads

import (
	"context"
	"errors"
	"fmt"
	"os"
	"strings"

	"github.com/lgldsilva/jackui/internal/dbutil"
)

// claimWait bounds the wait for the writers a claim has to let through.
const claimWait = `SET LOCAL lock_timeout = '10s'`

// policyHeldSQL keeps the access policy as it is while files are deleted under it;
// its writers take auth.PolicyLockSQL, the exclusive side.
const policyHeldSQL = `SELECT pg_advisory_xact_lock_shared(hashtext('jackui.access_policy'))`

// FilesClaim is a claim on downloaded files (see ClaimFiles).
type FilesClaim struct {
	tx    *dbutil.Tx
	letGo context.CancelFunc
}

// Reads makes the reads of ctx go through the claim's own connection: writers that
// wait for the claim may have taken all the others.
func (c *FilesClaim) Reads(ctx context.Context) context.Context {
	return dbutil.WithReader(ctx, c.tx)
}

// Held returns an error once the database has let the claim go, with the connection.
func (c *FilesClaim) Held(ctx context.Context) error {
	_, err := c.tx.ExecContext(ctx, `SELECT 1`)
	return err
}

// Release ends the claim.
func (c *FilesClaim) Release() {
	_ = c.tx.Rollback()
	c.letGo()
}

// ClaimFiles keeps every new use of downloaded files out of the tables, and the
// access policy unchanged, until it is released. Hold it briefly. ctx bounds the
// wait only: the end of it later must not let the claim go while files are deleted.
func (s *Store) ClaimFiles(ctx context.Context) (claim *FilesClaim, err error) {
	held, letGo := context.WithCancel(context.WithoutCancel(ctx))
	waited := context.AfterFunc(ctx, letGo)
	defer func() {
		if !waited() && err == nil {
			claim.Release()
			claim, err = nil, ctx.Err()
		}
		if err != nil {
			letGo()
		}
	}()
	tx, err := s.db.BeginTx(held, nil)
	if err != nil {
		return nil, err
	}
	for _, q := range []string{claimWait, policyHeldSQL, dbutil.FilesRemovalLockSQL} {
		if _, err := tx.ExecContext(held, q); err != nil {
			_ = tx.Rollback()
			return nil, err
		}
	}
	return &FilesClaim{tx, letGo}, nil
}

// useFiles is the other side of ClaimFiles, for a transaction about to record
// that something uses a file. Taken before any row.
func useFiles(ctx context.Context, x execer) error {
	_, err := x.ExecContext(ctx, dbutil.FilesUseLockSQL)
	return err
}

// updatePath runs one UPDATE that gives a row a place on the disk.
func (s *Store) updatePath(ctx context.Context, query string, args ...any) error {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()
	if err := useFiles(ctx, tx); err != nil {
		return err
	}
	if _, err := tx.ExecContext(ctx, query, args...); err != nil { // NOSONAR: go:S2077 — the callers pass constants
		return err
	}
	return tx.Commit()
}

// ErrLinkGone: the file a link would point at is no longer the one examined.
var ErrLinkGone = errors.New("the file is no longer there")

// sameFileAt returns a check that path still leads to the file it does now.
func sameFileAt(path string) func() error {
	first, err := os.Stat(path)
	return checkFileAt(path, first, err)
}

func checkFileAt(path string, first os.FileInfo, err error) func() error {
	return func() error {
		if err != nil {
			return fmt.Errorf("%w: %w", ErrLinkGone, err)
		}
		if now, err := os.Stat(path); err != nil || !os.SameFile(first, now) || first.Size() != now.Size() || !first.ModTime().Equal(now.ModTime()) {
			return ErrLinkGone
		}
		return nil
	}
}

// DriveSeedPaths returns the folders, on the primary, where published copies are
// seeded from. They are never a place to delete downloads from.
func (s *Store) DriveSeedPaths(ctx context.Context) ([]string, error) {
	rows, err := dbutil.ReaderFrom(ctx, s.db).QueryContext(ctx, `SELECT seed_path FROM publication_drive_destinations WHERE seed_path <> ''`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []string
	for rows.Next() {
		var p string
		if err := rows.Scan(&p); err != nil {
			return nil, err
		}
		out = append(out, strings.TrimSpace(p))
	}
	return out, rows.Err()
}
