package vault

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"time"

	"github.com/lgldsilva/jackui/internal/dbutil"
)

// Job kinds and states, as stored in atrest_jobs.
const (
	JobMigration = "migration"
	JobRotation  = "rotation"

	JobIdle      = "idle"
	JobRunning   = "running"
	JobPaused    = "paused"
	JobCompleted = "completed"
	JobFailed    = "failed"
)

var (
	// ErrJobNotFound reports an unknown job id.
	ErrJobNotFound = errors.New("vault: job not found")
	// ErrJobActive refuses a second job while one of the same kind is
	// running or paused on the scope.
	ErrJobActive = errors.New("vault: a job of this kind is already active on the mount")
	// ErrJobState refuses a transition the job's state does not allow.
	ErrJobState = errors.New("vault: job state does not allow this")
	// ErrLeaseLost reports that another instance owns the job's lease.
	ErrLeaseLost = errors.New("vault: job lease is held by another instance")
)

// Job is one background job row. Ownership follows the node-lease pattern:
// owner_instance + lease_until keep exactly one runner, and progress makes the
// job resumable after a crash.
type Job struct {
	ID         string    `json:"id"`
	Kind       string    `json:"kind"`
	ScopeID    string    `json:"scopeId"`
	MountName  string    `json:"mount"`
	State      string    `json:"state"`
	FilesTotal int64     `json:"filesTotal"`
	FilesDone  int64     `json:"filesDone"`
	BytesTotal int64     `json:"bytesTotal"`
	BytesDone  int64     `json:"bytesDone"`
	Cursor     string    `json:"current,omitempty"`
	LastError  string    `json:"lastError"`
	Owner      string    `json:"-"`
	LeaseUntil time.Time `json:"-"`
	UpdatedAt  time.Time `json:"updatedAt"`
}

// Active reports a job that still owns its mount (running or paused, or
// failed midway: the tree may hold two keys until it is resumed).
func (j Job) Active() bool {
	return j.State == JobRunning || j.State == JobPaused || j.State == JobFailed
}

const jobSelect = `
	SELECT j.id, j.kind, j.scope_id, sc.mount_name, j.state, j.files_total, j.files_done,
	       j.bytes_total, j.bytes_done, COALESCE(j.cursor_path, ''),
	       COALESCE(j.last_error, ''), COALESCE(j.owner_instance, ''), j.lease_until, j.updated_at
	FROM atrest_jobs j JOIN atrest_scopes sc ON sc.id = j.scope_id`

// Job returns one job by id.
func (s *Store) Job(ctx context.Context, id string) (Job, error) {
	jobs, err := s.queryJobs(ctx, jobSelect+` WHERE j.id = ?`, id)
	if err != nil {
		return Job{}, err
	}
	if len(jobs) == 0 {
		return Job{}, ErrJobNotFound
	}
	return jobs[0], nil
}

// Jobs lists the jobs of one kind (every scope), newest first.
func (s *Store) Jobs(ctx context.Context, kind string) ([]Job, error) {
	return s.queryJobs(ctx, jobSelect+` WHERE j.kind = ? ORDER BY j.updated_at DESC`, kind)
}

func (s *Store) queryJobs(ctx context.Context, query string, args ...any) ([]Job, error) {
	rows, err := s.db.QueryContext(ctx, dbutil.Rebind(query), args...)
	if err != nil {
		return nil, fmt.Errorf("vault: query jobs: %w", err)
	}
	defer rows.Close()
	var out []Job
	for rows.Next() {
		var j Job
		var lease sql.NullTime
		if err := rows.Scan(&j.ID, &j.Kind, &j.ScopeID, &j.MountName, &j.State, &j.FilesTotal,
			&j.FilesDone, &j.BytesTotal, &j.BytesDone, &j.Cursor, &j.LastError, &j.Owner, &lease, &j.UpdatedAt); err != nil {
			return nil, fmt.Errorf("vault: scan job: %w", err)
		}
		j.LeaseUntil = lease.Time
		out = append(out, j)
	}
	return out, rows.Err()
}

// AcquireLease makes owner the job's runner until now+ttl when the lease is
// free, expired, or already owner's. Renewing is the same call. Only a running
// job can be leased, so a renewal racing completion or a pause never leaves a
// lease on a finished job.
func (s *Store) AcquireLease(ctx context.Context, id, owner string, ttl time.Duration) error {
	res, err := s.db.ExecContext(ctx, dbutil.Rebind(`
		UPDATE atrest_jobs
		SET owner_instance = ?, lease_until = now() + (? * interval '1 millisecond'), updated_at = now()
		WHERE id = ? AND state = 'running' AND (owner_instance IS NULL OR owner_instance = ? OR lease_until IS NULL OR lease_until < now())`),
		owner, ttl.Milliseconds(), id, owner)
	if err != nil {
		return fmt.Errorf("vault: acquire lease: %w", err)
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return ErrLeaseLost
	}
	return nil
}

// ReleaseLease frees owner's lease (a paused or finished job).
func (s *Store) ReleaseLease(ctx context.Context, id, owner string) error {
	_, err := s.db.ExecContext(ctx, dbutil.Rebind(`
		UPDATE atrest_jobs SET owner_instance = NULL, lease_until = NULL, updated_at = now()
		WHERE id = ? AND owner_instance = ?`), id, owner)
	if err != nil {
		return fmt.Errorf("vault: release lease: %w", err)
	}
	return nil
}

// SetProgress records progress; only the lease owner may write it.
func (s *Store) SetProgress(ctx context.Context, id, owner string, done, total int64) error {
	return s.ownedUpdate(ctx, id, owner,
		`files_done = ?, files_total = ?`, done, total)
}

// SetJobState moves the job to state (with lastError, "" clears it); only the
// lease owner may write it.
func (s *Store) SetJobState(ctx context.Context, id, owner, state, lastError string) error {
	return s.ownedUpdate(ctx, id, owner, `state = ?, last_error = NULLIF(?, '')`, state, lastError)
}

// ownedUpdate applies set to the job only while owner holds the lease.
func (s *Store) ownedUpdate(ctx context.Context, id, owner, set string, args ...any) error {
	args = append(args, id, owner)
	res, err := s.db.ExecContext(ctx, dbutil.Rebind(`UPDATE atrest_jobs SET `+set+`, updated_at = now()
		WHERE id = ? AND owner_instance = ?`), args...) // #nosec G202 -- set is a constant fragment
	if err != nil {
		return fmt.Errorf("vault: update job: %w", err)
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return ErrLeaseLost
	}
	return nil
}

// RequestPause marks a running job paused for its runner to notice; it is the
// admin's cross-instance stop signal. A job in any other state is ErrJobState.
func (s *Store) RequestPause(ctx context.Context, id string) error {
	return s.transition(ctx, id, JobPaused, JobRunning)
}

// RequestResume marks a paused or failed job running again, for a runner to
// pick up. Any other state is ErrJobState.
func (s *Store) RequestResume(ctx context.Context, id string) error {
	return s.transition(ctx, id, JobRunning, JobPaused, JobFailed)
}

// transition moves a job from one of from to to, unowned.
func (s *Store) transition(ctx context.Context, id, to string, from ...string) error {
	j, err := s.Job(ctx, id)
	if err != nil {
		return err
	}
	allowed := false
	for _, f := range from {
		allowed = allowed || j.State == f
	}
	if !allowed {
		return fmt.Errorf("%w: job is %s", ErrJobState, j.State)
	}
	res, err := s.db.ExecContext(ctx, dbutil.Rebind(`
		UPDATE atrest_jobs SET state = ?, last_error = CASE WHEN ? = 'running' THEN NULL ELSE last_error END,
		       updated_at = now()
		WHERE id = ? AND state = ?`), to, to, id, j.State)
	if err != nil {
		return fmt.Errorf("vault: job transition: %w", err)
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return fmt.Errorf("%w: job changed concurrently", ErrJobState)
	}
	return nil
}

// newJobID reuses the scope id generator (random 128-bit hex).
func newJobID() (string, error) { return newScopeID() }
