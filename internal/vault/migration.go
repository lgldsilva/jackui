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
	if states[JobMigration] == JobRunning {
		return ErrJobActive
	}
	if (Job{State: states[JobRotation]}).Active() {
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
	if states[JobMigration] == JobRunning {
		return ErrOtherJobActive
	}
	return nil
}

// jobStates maps job kind to state for one scope.
func jobStates(ctx context.Context, tx *dbutil.Tx, scopeID string) (out map[string]string, err error) {
	rows, err := tx.QueryContext(ctx, dbutil.Rebind(
		`SELECT kind, state FROM atrest_jobs WHERE scope_id = ?`), scopeID)
	if err != nil {
		return nil, err
	}
	defer func() {
		if cerr := rows.Close(); err == nil {
			err = cerr
		}
	}()
	out = map[string]string{}
	for rows.Next() {
		var kind, state string
		if err := rows.Scan(&kind, &state); err != nil {
			return nil, err
		}
		out[kind] = state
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

// SaveMigrationProgress records a migration's progress; only the lease owner
// may write it (ErrLeaseLost otherwise).
func (s *Store) SaveMigrationProgress(ctx context.Context, id, owner string, p MigrationProgress) error {
	return s.ownedUpdate(ctx, id, owner,
		`files_done = ?, files_total = ?, bytes_done = ?, bytes_total = ?, cursor_path = NULLIF(?, '')`,
		p.FilesDone, p.FilesTotal, p.BytesDone, p.BytesTotal, p.Cursor)
}
