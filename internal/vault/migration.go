package vault

import (
	"context"
	"errors"
	"fmt"

	"github.com/lgldsilva/jackui/internal/dbutil"
)

// ErrOtherJobActive refuses a job while a job of the other kind owns the
// mount: a migration while a rotation is unfinished (the tree holds two
// keys), or a rotation while a migration walks the tree.
var ErrOtherJobActive = errors.New("vault: another at-rest job is active on the mount")

// MigrationProgress is the persisted progress of a migration job. Cursor is
// the mount-relative path the runner is on; it never holds key material.
type MigrationProgress struct {
	FilesDone, FilesTotal int64
	BytesDone, BytesTotal int64
	Cursor                string
}

// BeginMigration starts, resumes or restarts the migration job of a mount: the
// row goes to the running state with no owner, for a runner to lease. A
// migration already running is ErrJobActive; an unfinished rotation of the
// mount is ErrOtherJobActive. A paused or failed job keeps its progress
// (the work itself is idempotent); a completed one starts from zero.
func (s *Store) BeginMigration(ctx context.Context, mountName string) (Job, error) {
	var jobID string
	err := s.inTx(ctx, func(tx *dbutil.Tx) error {
		scopeID, _, err := lockScope(ctx, tx, mountName)
		if err != nil {
			return err
		}
		if err := refuseMigrationConflicts(ctx, tx, scopeID); err != nil {
			return err
		}
		jobID, err = upsertMigrationJob(ctx, tx, scopeID)
		return err
	})
	if err != nil {
		return Job{}, err
	}
	return s.Job(ctx, jobID)
}

// refuseMigrationConflicts refuses a second migration runner and a migration
// on a mount whose rotation is unfinished.
func refuseMigrationConflicts(ctx context.Context, tx *dbutil.Tx, scopeID string) error {
	states, err := jobStates(ctx, tx, scopeID)
	if err != nil {
		return err
	}
	if states[JobMigration].busy() {
		return ErrJobActive
	}
	if (Job{State: states[JobRotation].state}).Active() {
		return ErrOtherJobActive
	}
	return nil
}

// refuseRunningMigration refuses a rotation while a migration runs.
func refuseRunningMigration(ctx context.Context, tx *dbutil.Tx, scopeID string) error {
	states, err := jobStates(ctx, tx, scopeID)
	if err != nil {
		return err
	}
	if states[JobMigration].busy() {
		return ErrOtherJobActive
	}
	return nil
}

// jobState is one job row's state and whether a runner still holds its lease.
type jobState struct {
	state string
	held  bool
}

// busy reports a migration that may still be converting files: running, or
// paused while its runner has not yet noticed and released the lease. A
// resume (or a rotation) in that window would run beside the old holder.
func (j jobState) busy() bool {
	return j.state == JobRunning || (j.state == JobPaused && j.held)
}

// jobStates maps job kind to state for one scope.
func jobStates(ctx context.Context, tx *dbutil.Tx, scopeID string) (out map[string]jobState, err error) {
	rows, err := tx.QueryContext(ctx, dbutil.Rebind(`SELECT kind, state,
		owner_instance IS NOT NULL AND lease_until IS NOT NULL AND lease_until > now()
		FROM atrest_jobs WHERE scope_id = ?`), scopeID)
	if err != nil {
		return nil, err
	}
	defer func() {
		if cerr := rows.Close(); err == nil {
			err = cerr
		}
	}()
	out = map[string]jobState{}
	for rows.Next() {
		var kind string
		var j jobState
		if err := rows.Scan(&kind, &j.state, &j.held); err != nil {
			return nil, err
		}
		out[kind] = j
	}
	return out, rows.Err()
}

// upsertMigrationJob (re)creates the scope's migration job row as running.
func upsertMigrationJob(ctx context.Context, tx *dbutil.Tx, scopeID string) (string, error) {
	id, err := newJobID()
	if err != nil {
		return "", err
	}
	err = tx.QueryRowContext(ctx, dbutil.Rebind(`
		INSERT INTO atrest_jobs (id, kind, scope_id, state, started_at) VALUES (?, ?, ?, 'running', now())
		ON CONFLICT (kind, scope_id) DO UPDATE SET
			state = 'running', last_error = NULL, owner_instance = NULL, lease_until = NULL,
			files_done  = CASE WHEN atrest_jobs.state = 'completed' THEN 0 ELSE atrest_jobs.files_done END,
			bytes_done  = CASE WHEN atrest_jobs.state = 'completed' THEN 0 ELSE atrest_jobs.bytes_done END,
			cursor_path = CASE WHEN atrest_jobs.state = 'completed' THEN NULL ELSE atrest_jobs.cursor_path END,
			started_at = now(), updated_at = now()
		RETURNING id`), id, JobMigration, scopeID).Scan(&id)
	if err != nil {
		return "", fmt.Errorf("vault: migration job: %w", err)
	}
	return id, nil
}

// MigrationJob returns the migration job of a mount, or ErrJobNotFound.
func (s *Store) MigrationJob(ctx context.Context, mountName string) (Job, error) {
	jobs, err := s.queryJobs(ctx, jobSelect+` WHERE j.kind = ? AND sc.mount_name = ?`, JobMigration, mountName)
	if err != nil {
		return Job{}, err
	}
	if len(jobs) == 0 {
		return Job{}, ErrJobNotFound
	}
	return jobs[0], nil
}

// SaveMigrationProgress records a migration's progress. Only the lease owner
// of a RUNNING job may write it (ErrLeaseLost otherwise): a pause stops the
// holder at its next progress write, not only at its next renewal.
func (s *Store) SaveMigrationProgress(ctx context.Context, id, owner string, p MigrationProgress) error {
	res, err := s.db.ExecContext(ctx, dbutil.Rebind(`UPDATE atrest_jobs SET
		files_done = ?, files_total = ?, bytes_done = ?, bytes_total = ?, cursor_path = NULLIF(?, ''),
		updated_at = now()
		WHERE id = ? AND owner_instance = ? AND state = 'running'`),
		p.FilesDone, p.FilesTotal, p.BytesDone, p.BytesTotal, p.Cursor, id, owner)
	if err != nil {
		return fmt.Errorf("vault: update job: %w", err)
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return ErrLeaseLost
	}
	return nil
}
