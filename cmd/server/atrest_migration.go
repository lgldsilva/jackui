package main

import (
	"context"
	"errors"
	"fmt"
	"sync"
	"time"

	"github.com/lgldsilva/jackui/internal/config"
	"github.com/lgldsilva/jackui/internal/encmigrate"
)

// Migration errors map to HTTP statuses in the handlers.
var (
	// ErrMigrationMount reports a mount that is not configured as encrypted.
	ErrMigrationMount = errors.New("mount is not configured as encrypted")
	// ErrMigrationBusy reports a migration already running for the mount.
	ErrMigrationBusy = errors.New("migration already running")
)

// migrationStatus is the JSON/UI view of one mount's migration.
type migrationStatus struct {
	Mount      string `json:"mount"`
	State      string `json:"state"` // idle | running | paused | completed | failed
	FilesTotal int64  `json:"filesTotal"`
	FilesDone  int64  `json:"filesDone"`
	BytesTotal int64  `json:"bytesTotal"`
	BytesDone  int64  `json:"bytesDone"`
	Current    string `json:"current,omitempty"`
	Error      string `json:"error,omitempty"`
}

// migrationRunner runs one migration per mount, in memory, on the primary. The
// job itself (encmigrate) is resumable; restarting the process leaves the
// plaintext sources in place and the next Start finishes them.
type migrationRunner struct {
	resolver *atrestStorageResolver
	mounts   func() []config.ExternalMount

	mu   sync.Mutex
	jobs map[string]*migrationJob

	// onProgress, when set (tests only), runs after each progress update with
	// the job's context, outside the job lock.
	onProgress func(ctx context.Context)
}

type migrationJob struct {
	mu     sync.Mutex
	status migrationStatus
	cancel context.CancelFunc
}

func newMigrationRunner(resolver *atrestStorageResolver, mounts func() []config.ExternalMount) *migrationRunner {
	return &migrationRunner{resolver: resolver, mounts: mounts, jobs: map[string]*migrationJob{}}
}

// Start launches (or reports) the migration for a configured encrypted mount.
func (r *migrationRunner) Start(mount string) (migrationStatus, error) {
	m, ok := encryptedMountByName(r.mounts(), mount)
	if !ok {
		return migrationStatus{}, fmt.Errorf("%w: %q", ErrMigrationMount, mount)
	}
	r.mu.Lock()
	if job, ok := r.jobs[mount]; ok {
		job.mu.Lock()
		running := job.status.State == "running"
		job.mu.Unlock()
		if running {
			r.mu.Unlock()
			return migrationStatus{}, fmt.Errorf("%w: %q", ErrMigrationBusy, mount)
		}
	}
	ns, key, _, err := r.resolver.NamespaceFor(mount)
	if err != nil {
		r.mu.Unlock()
		return migrationStatus{}, err
	}
	ctx, cancel := context.WithCancel(context.Background())
	job := &migrationJob{cancel: cancel, status: migrationStatus{Mount: mount, State: "running"}}
	r.jobs[mount] = job
	r.mu.Unlock()

	go func() {
		err := encmigrate.Run(ctx, ns, m.Path, key, func(p encmigrate.Progress) {
			job.mu.Lock()
			job.status.FilesTotal = p.FilesTotal
			job.status.FilesDone = p.FilesDone
			job.status.BytesTotal = p.BytesTotal
			job.status.BytesDone = p.BytesDone
			job.status.Current = p.Current
			job.mu.Unlock()
			if r.onProgress != nil {
				r.onProgress(ctx)
			}
		})
		job.mu.Lock()
		switch {
		case err == nil:
			job.status.State = "completed"
		case errors.Is(err, context.Canceled):
			job.status.State = "paused"
		default:
			job.status.State = "failed"
			job.status.Error = err.Error()
		}
		job.status.Current = ""
		job.mu.Unlock()
		cancel()
	}()
	return job.snapshot(), nil
}

// Pause stops a running migration; Start resumes it (the job is idempotent).
func (r *migrationRunner) Pause(mount string) (migrationStatus, error) {
	r.mu.Lock()
	job, ok := r.jobs[mount]
	r.mu.Unlock()
	if !ok {
		return migrationStatus{Mount: mount, State: "idle"}, nil
	}
	job.mu.Lock()
	running := job.status.State == "running"
	job.mu.Unlock()
	if !running {
		return job.snapshot(), nil
	}
	job.cancel()
	// Wait briefly for the goroutine to record "paused" for the response.
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		if snap := job.snapshot(); snap.State != "running" {
			return snap, nil
		}
		time.Sleep(20 * time.Millisecond)
	}
	return job.snapshot(), nil
}

// Snapshot reports the last known state for a mount.
func (r *migrationRunner) Snapshot(mount string) migrationStatus {
	r.mu.Lock()
	job, ok := r.jobs[mount]
	r.mu.Unlock()
	if !ok {
		return migrationStatus{Mount: mount, State: "idle"}
	}
	return job.snapshot()
}

// All lists known jobs plus configured encrypted mounts with no job yet.
func (r *migrationRunner) All() []migrationStatus {
	out := make([]migrationStatus, 0, len(r.mounts()))
	for _, m := range r.mounts() {
		if !m.Encrypt {
			continue
		}
		out = append(out, r.Snapshot(m.Name))
	}
	return out
}

func (j *migrationJob) snapshot() migrationStatus {
	j.mu.Lock()
	defer j.mu.Unlock()
	return j.status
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
