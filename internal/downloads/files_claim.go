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

// ClaimFiles keeps every new use of downloaded files out of the tables, and the
// access policy unchanged, until release is called. Hold it briefly. ctx bounds the
// wait only: the end of it later must not let the claim go while files are deleted.
func (s *Store) ClaimFiles(ctx context.Context) (release func(), err error) {
	held, letGo := context.WithCancel(context.WithoutCancel(ctx))
	waited := context.AfterFunc(ctx, letGo)
	defer func() {
		if !waited() && err == nil {
			release()
			release, err = nil, ctx.Err()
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
	return func() { _ = tx.Rollback(); letGo() }, nil
}

// useFiles is the other side of ClaimFiles, for a transaction about to record
// that something uses a file. Taken before any row.
func useFiles(ctx context.Context, x execer) error {
	_, err := x.ExecContext(ctx, dbutil.FilesUseLockSQL)
	return err
}

// ErrLinkGone: the file a link would point at is no longer the one examined.
var ErrLinkGone = errors.New("the file is no longer there")

// sameFileAt returns a check that path still leads to the file it does now.
func sameFileAt(path string) func() error {
	first, err := os.Stat(path)
	return func() error {
		if err != nil {
			return fmt.Errorf("%w: %w", ErrLinkGone, err)
		}
		if now, err := os.Stat(path); err != nil || !os.SameFile(first, now) {
			return ErrLinkGone
		}
		return nil
	}
}

// DriveSeedPaths returns the folders, on the primary, where published copies are
// seeded from. They are never a place to delete downloads from.
func (s *Store) DriveSeedPaths(ctx context.Context) ([]string, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT seed_path FROM publication_drive_destinations WHERE seed_path <> ''`)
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
