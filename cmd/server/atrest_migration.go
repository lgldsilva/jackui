package main

import (
	"context"
	"errors"
	"fmt"
	"log"
	"sync"
	"time"

	"github.com/lgldsilva/jackui/internal/config"
	"github.com/lgldsilva/jackui/internal/encmigrate"
	"github.com/lgldsilva/jackui/internal/vault"
)

// ErrMigrationMount reports a mount that is not configured as encrypted.
var ErrMigrationMount = errors.New("mount is not configured as encrypted")

// migrationSweepEvery is how often every instance re-reads the migration jobs:
// a running job whose holder died is taken over once its lease expires.
const migrationSweepEvery = 15 * time.Second

// migrationStatus is the JSON/UI view of one mount's migration.
type migrationStatus struct {
	Mount      string `json:"mount"`
	JobID      string `json:"jobId,omitempty"`
	State      string `json:"state"` // idle | running | paused | completed | failed
	FilesTotal int64  `json:"filesTotal"`
	FilesDone  int64  `json:"filesDone"`
	BytesTotal int64  `json:"bytesTotal"`
	BytesDone  int64  `json:"bytesDone"`
	Current    string `json:"current,omitempty"`
	Error      string `json:"error,omitempty"`
	// Legacy* count the plaintext files left (only when asked: it walks the
	// mount).
	LegacyFiles *int64 `json:"legacyFiles,omitempty"`
	LegacyBytes *int64 `json:"legacyBytes,omitempty"`
}

// migrationStore is the slice of vault.Store the runner needs.
type migrationStore interface {
	encmigrate.JobStore
	BeginMigration(ctx context.Context, mountName string) (vault.Job, error)
	MigrationJob(ctx context.Context, mountName string) (vault.Job, error)
	Jobs(ctx context.Context, kind string) ([]vault.Job, error)
	RequestPause(ctx context.Context, id string) error
}

// migrationRunner runs the admin-triggered migration of plaintext libraries.
// The job row (atrest_jobs, kind migration) is the source of truth: its lease
// keeps one runner across instances, and a crashed holder's job is resumed by
// the next Sweep once the lease expires.
type migrationRunner struct {
	store    migrationStore
	resolver *atrestStorageResolver
	mounts   func() []config.ExternalMount
	owner    string
	ttl      time.Duration // lease TTL (tests shorten it)

	base context.Context // ends at shutdown
	stop context.CancelFunc

	mu   sync.Mutex
	live map[string]*liveMigration // by job id, runs on this instance
	wg   sync.WaitGroup

	// onProgress, when set (tests only), runs after each progress update with
	// the job's context.
	onProgress func(ctx context.Context)
}

// liveMigration is a run on this instance: its cancel and freshest progress.
type liveMigration struct {
	cancel context.CancelFunc
	done   chan struct{}
	mu     sync.Mutex
	last   encmigrate.Progress
}

func newMigrationRunner(store migrationStore, resolver *atrestStorageResolver, mounts func() []config.ExternalMount) *migrationRunner {
	base, stop := context.WithCancel(context.Background())
	return &migrationRunner{store: store, resolver: resolver, mounts: mounts, owner: instanceID(),
		ttl: encmigrate.DefaultLeaseTTL, base: base, stop: stop, live: map[string]*liveMigration{}}
}

// Start begins, resumes or restarts the migration of a configured encrypted
// mount and runs it in the background.
func (r *migrationRunner) Start(ctx context.Context, mount string) (migrationStatus, error) {
	if _, ok := encryptedMountByName(r.mounts(), mount); !ok {
		return migrationStatus{}, fmt.Errorf("%w: %q", ErrMigrationMount, mount)
	}
	// Opening the namespace creates the scope row and refuses a fenced mount.
	if _, _, _, err := r.resolver.NamespaceFor(mount); err != nil {
		return migrationStatus{}, err
	}
	job, err := r.store.BeginMigration(ctx, mount)
	if err != nil {
		return migrationStatus{}, err
	}
	r.launch(job)
	return r.status(job), nil
}

// Pause stops a running migration from any instance; Start resumes it.
func (r *migrationRunner) Pause(ctx context.Context, mount string) (migrationStatus, error) {
	job, err := r.store.MigrationJob(ctx, mount)
	if errors.Is(err, vault.ErrJobNotFound) {
		return migrationStatus{Mount: mount, State: vault.JobIdle}, nil
	}
	if err != nil {
		return migrationStatus{}, err
	}
	if job.State == vault.JobRunning {
		if err := r.store.RequestPause(ctx, job.ID); err != nil && !errors.Is(err, vault.ErrJobState) {
			return migrationStatus{}, err
		}
		r.stopLocal(job.ID, 5*time.Second)
	}
	return r.Snapshot(ctx, mount)
}

// Snapshot reports a mount's job, with this instance's live progress when it
// runs it (the row is written at most once a second).
func (r *migrationRunner) Snapshot(ctx context.Context, mount string) (migrationStatus, error) {
	job, err := r.store.MigrationJob(ctx, mount)
	if errors.Is(err, vault.ErrJobNotFound) {
		return migrationStatus{Mount: mount, State: vault.JobIdle}, nil
	}
	if err != nil {
		return migrationStatus{}, err
	}
	return r.status(job), nil
}

// All lists every configured encrypted mount's migration.
func (r *migrationRunner) All(ctx context.Context) ([]migrationStatus, error) {
	out := []migrationStatus{}
	for _, m := range r.mounts() {
		if !m.Encrypt {
			continue
		}
		st, err := r.Snapshot(ctx, m.Name)
		if err != nil {
			return nil, err
		}
		out = append(out, st)
	}
	return out, nil
}

// Running reports a migration running on mount, on any instance. An unknown
// state counts as running: refusing a rotation is safe, racing one is not.
func (r *migrationRunner) Running(mount string) bool {
	ctx, cancel := context.WithTimeout(r.base, 5*time.Second)
	defer cancel()
	job, err := r.store.MigrationJob(ctx, mount)
	if errors.Is(err, vault.ErrJobNotFound) {
		return false
	}
	return err != nil || job.State == vault.JobRunning
}

// LegacyCount walks the mount and counts the plaintext files left.
func (r *migrationRunner) LegacyCount(ctx context.Context, mount string) (files, bytes int64, err error) {
	m, ok := encryptedMountByName(r.mounts(), mount)
	if !ok {
		return 0, 0, fmt.Errorf("%w: %q", ErrMigrationMount, mount)
	}
	return encmigrate.CountLegacy(ctx, m.Path)
}

func (r *migrationRunner) status(job vault.Job) migrationStatus {
	st := migrationStatus{Mount: job.MountName, JobID: job.ID, State: job.State,
		FilesTotal: job.FilesTotal, FilesDone: job.FilesDone, BytesTotal: job.BytesTotal,
		BytesDone: job.BytesDone, Current: job.Cursor, Error: job.LastError}
	r.mu.Lock()
	lm := r.live[job.ID]
	r.mu.Unlock()
	if lm != nil && job.State == vault.JobRunning {
		lm.mu.Lock()
		p := lm.last
		lm.mu.Unlock()
		if p.FilesTotal > 0 || p.BytesTotal > 0 {
			st.FilesTotal, st.FilesDone = p.FilesTotal, p.FilesDone
			st.BytesTotal, st.BytesDone, st.Current = p.BytesTotal, p.BytesDone, p.Current
		}
	}
	if job.State != vault.JobRunning {
		st.Current = ""
	}
	return st
}

// encryptedMountByName finds a configured encrypted mount by name.
func encryptedMountByName(mounts []config.ExternalMount, name string) (config.ExternalMount, bool) {
	for _, m := range mounts {
		if m.Name == name && m.Encrypt {
			return m, true
		}
	}
	return config.ExternalMount{}, false
}

func logMigration(format string, args ...any) { log.Printf(format, args...) }
