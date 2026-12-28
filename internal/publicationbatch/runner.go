// Package publicationbatch runs a user's "publish these thousands of files
// to Drive" request in the background, on the server's own lifetime: the
// browser tab that asked may close, the job goes on. A job only CREATES the
// publication intents (the node's publication worker uploads them later,
// one at a time), so it is short — seconds for a 14,000-file pack — and it
// is idempotent: asking again after a restart creates what is missing and
// finds the rest. Jobs live in memory; a finished job is kept a while so
// the page that asked can read its outcome.
package publicationbatch

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"log/slog"
	"sync"
	"time"
)

var (
	// ErrBusy: too many jobs are running (for this owner or the node).
	ErrBusy = errors.New("publicationbatch: too many batch requests running")
	// ErrInvalid: a nil runner, owner or run function.
	ErrInvalid = errors.New("publicationbatch: invalid argument")
)

// Progress is a job's counts so far.
type Progress struct {
	Total, Done, Created, Existing, Skipped, Failed int
	// FirstError is the user-facing reason of the first refused file.
	FirstError string
	// Files are the files refused, skipped or already published (nil when the batch is
	// too big to list them). Append-only: snapshots share it.
	Files []File
}

// File is the outcome of one file that was not created.
type File struct {
	Index int
	// Error is the user-facing reason of a refusal; "" = already published,
	// in Folder.
	Error, Folder string
	// Skipped: an empty file, with nothing to publish.
	Skipped bool
}

// Status of a job.
const (
	Running  = "running"
	Finished = "finished"
	// Aborted: the job stopped before every file was handled (Error says
	// why); running the same request again resumes it.
	Aborted = "aborted"
)

// Snapshot is what a caller sees of a job.
type Snapshot struct {
	ID         string
	Status     string
	Progress   Progress
	Error      string
	StartedAt  time.Time
	FinishedAt *time.Time
}

// RunFunc does the job: it reports progress as it goes and returns the final
// progress and, when it stopped early, a user-facing reason.
type RunFunc func(ctx context.Context, report func(Progress)) (Progress, string)

// Config bounds a Runner.
type Config struct {
	// MaxPerOwner and MaxRunning bound the jobs running at once (defaults 2
	// and 8): each holds a database connection while it writes.
	MaxPerOwner, MaxRunning int
	// Keep is how long a finished job stays readable (default 1h).
	Keep time.Duration
	// Timeout bounds one job (default 30m).
	Timeout time.Duration
}

type job struct {
	owner int64
	key   string
	snap  Snapshot
}

// Runner starts and tracks jobs.
type Runner struct {
	ctx  context.Context // NOSONAR: go:S8242 — the Runner's lifetime: every job derives its own ctx from it and ends with it (shutdown)
	cfg  Config
	now  func() time.Time
	mu   sync.Mutex
	jobs map[string]*job
	wg   sync.WaitGroup
}

// New returns a Runner whose jobs run on ctx (the server's lifetime).
func New(ctx context.Context, cfg Config) *Runner {
	if cfg.MaxPerOwner <= 0 {
		cfg.MaxPerOwner = 2
	}
	if cfg.MaxRunning <= 0 {
		cfg.MaxRunning = 8
	}
	if cfg.Keep <= 0 {
		cfg.Keep = time.Hour
	}
	if cfg.Timeout <= 0 {
		cfg.Timeout = 30 * time.Minute
	}
	return &Runner{ctx: ctx, cfg: cfg, now: time.Now, jobs: map[string]*job{}}
}

// Start runs fn for owner in the background. A job of the same owner and
// key still running is returned instead of starting another (asking twice
// is one job). ErrBusy when the limits are reached.
func (r *Runner) Start(owner int64, key string, fn RunFunc) (Snapshot, error) {
	if r == nil || owner <= 0 || fn == nil {
		return Snapshot{}, ErrInvalid
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	r.prune()
	running, mine := 0, 0
	for _, j := range r.jobs {
		if j.snap.Status != Running {
			continue
		}
		running++
		if j.owner == owner {
			if j.key == key {
				return j.snap, nil
			}
			mine++
		}
	}
	if running >= r.cfg.MaxRunning || mine >= r.cfg.MaxPerOwner {
		return Snapshot{}, ErrBusy
	}
	j := &job{owner: owner, key: key, snap: Snapshot{ID: newID(), Status: Running, StartedAt: r.now()}}
	r.jobs[j.snap.ID] = j
	r.wg.Add(1)
	go r.run(j, fn)
	return j.snap, nil
}

func (r *Runner) run(j *job, fn RunFunc) {
	defer r.wg.Done()
	ctx, cancel := context.WithTimeout(r.ctx, r.cfg.Timeout)
	defer cancel()
	report := func(p Progress) {
		r.mu.Lock()
		j.snap.Progress = p
		r.mu.Unlock()
	}
	var p Progress
	returned := false
	reason := "the batch stopped unexpectedly"
	defer func() {
		if rec := recover(); rec != nil {
			slog.Error("publication batch: job panicked", "job", j.snap.ID, "panic", rec)
		}
		r.mu.Lock()
		defer r.mu.Unlock()
		done := r.now()
		if returned { // a panic keeps the last progress reported
			j.snap.Progress = p
		}
		j.snap.FinishedAt = &done
		if reason == "" {
			j.snap.Status = Finished
		} else {
			j.snap.Status, j.snap.Error = Aborted, reason
		}
	}()
	p, reason = fn(ctx, report)
	returned = true
}

// Get returns the owner's job (false for another owner's or an unknown id).
func (r *Runner) Get(owner int64, id string) (Snapshot, bool) {
	if r == nil {
		return Snapshot{}, false
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	r.prune()
	j, ok := r.jobs[id]
	if !ok || j.owner != owner {
		return Snapshot{}, false
	}
	return j.snap, true
}

// Wait blocks until every job has returned (tests; shutdown).
func (r *Runner) Wait() { r.wg.Wait() }

// prune drops finished jobs older than Keep; callers hold mu.
func (r *Runner) prune() {
	cutoff := r.now().Add(-r.cfg.Keep)
	for id, j := range r.jobs {
		if j.snap.FinishedAt != nil && j.snap.FinishedAt.Before(cutoff) {
			delete(r.jobs, id)
		}
	}
}

func newID() string {
	var b [12]byte
	_, _ = rand.Read(b[:])
	return "batch-" + hex.EncodeToString(b[:])
}
