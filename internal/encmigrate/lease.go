package encmigrate

import (
	"context"
	"errors"
	"fmt"
	"sync"
	"time"

	"github.com/lgldsilva/jackui/internal/vault"
)

// Lease defaults: a crashed holder's job is taken over about a minute later.
const (
	DefaultLeaseTTL  = time.Minute
	defaultSaveEvery = time.Second
)

var (
	// ErrLeaseHeld reports that another live instance runs the job.
	ErrLeaseHeld = errors.New("encmigrate: another instance holds the migration lease")
	// ErrLeaseLost reports that this instance lost the lease mid-run (renewal
	// refused, or the local deadline passed without a confirmed renewal).
	ErrLeaseLost = errors.New("encmigrate: migration lease lost")
	// ErrPaused reports a pause requested through the job row.
	ErrPaused = errors.New("encmigrate: migration paused")
)

// JobStore is the slice of vault.Store a leased run needs. It follows the
// node-lease pattern (internal/nodelease): one owner at a time, expiry judged
// by the DATABASE clock, every progress write fenced on ownership.
type JobStore interface {
	AcquireLease(ctx context.Context, id, owner string, ttl time.Duration) error
	ReleaseLease(ctx context.Context, id, owner string) error
	SetJobState(ctx context.Context, id, owner, state, lastError string) error
	SaveMigrationProgress(ctx context.Context, id, owner string, p vault.MigrationProgress) error
	Job(ctx context.Context, id string) (vault.Job, error)
}

// LeaseConfig names the job and the owner of a leased run.
type LeaseConfig struct {
	Store JobStore
	JobID string
	Owner string
	// TTL is the lease length (DefaultLeaseTTL when zero). Renew is how often
	// it is renewed (TTL/3 when zero); SaveEvery throttles progress writes.
	TTL, Renew, SaveEvery time.Duration
	// OnProgress, when set, sees every progress report (live UI state).
	OnProgress func(Progress)
}

// Work is the migration body a leased run executes.
type Work func(ctx context.Context, progress func(Progress)) error

func (c LeaseConfig) withDefaults() (LeaseConfig, error) {
	if c.Store == nil || c.JobID == "" || c.Owner == "" {
		return c, errors.New("encmigrate: lease needs a store, a job id and an owner")
	}
	if c.TTL <= 0 {
		c.TTL = DefaultLeaseTTL
	}
	if c.Renew <= 0 || c.Renew >= c.TTL {
		c.Renew = c.TTL / 3
	}
	if c.SaveEvery <= 0 {
		c.SaveEvery = defaultSaveEvery
	}
	return c, nil
}

// RunLeased runs work while holding the job's lease and records the outcome on
// the job row.
//
// What it guarantees: work starts only after this owner won the lease, so two
// processes never migrate the same mount at once while both are healthy;
// every progress write is fenced on ownership; the run stops (ErrLeaseLost)
// when a renewal is refused or not confirmed before the LOCAL deadline (call
// start of the last good renewal + TTL), which precedes the database-side
// expiry, so a stalled holder stops before another instance may take over.
// A pause written to the row by any instance stops the run (ErrPaused). A
// crash leaves the row running with a lease that expires; the next runner
// resumes, and the job itself (Run) is idempotent.
//
// What it does not guarantee: that a holder frozen past its deadline (SIGSTOP,
// a hung disk) stops touching the files before another runner starts; the
// file protocol (stage → verify → commit → remove source) keeps every file
// either plaintext or a verified container in that case.
func RunLeased(ctx context.Context, cfg LeaseConfig, work Work) error {
	cfg, err := cfg.withDefaults()
	if err != nil {
		return err
	}
	start := time.Now()
	if err := cfg.Store.AcquireLease(ctx, cfg.JobID, cfg.Owner, cfg.TTL); err != nil {
		if errors.Is(err, vault.ErrLeaseLost) {
			return ErrLeaseHeld
		}
		return err
	}
	runCtx, cancel := context.WithCancelCause(ctx)
	defer cancel(nil)
	h := &leaseHolder{cfg: cfg, cancel: cancel, deadline: start.Add(cfg.TTL)}
	keepDone := make(chan struct{})
	go func() {
		defer close(keepDone)
		h.keep(runCtx)
	}()
	workErr := work(runCtx, h.progress(runCtx))
	cancel(nil)
	<-keepDone
	return h.finish(ctx, runCtx, workErr)
}

// leaseHolder renews the lease and fences progress writes for one run.
type leaseHolder struct {
	cfg    LeaseConfig
	cancel context.CancelCauseFunc

	mu       sync.Mutex
	deadline time.Time
	saved    time.Time
	last     Progress
}

// keep renews the lease every Renew until ctx ends, stopping the run when the
// lease is lost or a pause was requested.
func (h *leaseHolder) keep(ctx context.Context) {
	t := time.NewTicker(h.cfg.Renew)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		}
		if cause := h.renew(ctx); cause != nil {
			h.cancel(cause)
			return
		}
	}
}

// renew extends the lease once. The call is bounded by the current local
// deadline: a database that does not answer in time counts as a lost lease.
func (h *leaseHolder) renew(ctx context.Context) error {
	h.mu.Lock()
	deadline := h.deadline
	h.mu.Unlock()
	callStart := time.Now()
	if !callStart.Before(deadline) {
		return ErrLeaseLost
	}
	rctx, cancel := context.WithDeadline(ctx, deadline)
	defer cancel()
	if err := h.cfg.Store.AcquireLease(rctx, h.cfg.JobID, h.cfg.Owner, h.cfg.TTL); err != nil {
		if ctx.Err() != nil {
			return nil // the run is ending anyway
		}
		if h.pausedByRow(rctx) {
			return ErrPaused
		}
		return fmt.Errorf("%w: %v", ErrLeaseLost, err)
	}
	h.mu.Lock()
	h.deadline = callStart.Add(h.cfg.TTL)
	h.mu.Unlock()
	j, err := h.cfg.Store.Job(rctx, h.cfg.JobID)
	if err == nil && j.State != vault.JobRunning {
		return ErrPaused
	}
	return nil
}

// pausedByRow reports a job paused while this owner still holds it. Only a
// running job can be leased or record progress, so such a refusal is the
// pause, not a takeover.
func (h *leaseHolder) pausedByRow(ctx context.Context) bool {
	j, err := h.cfg.Store.Job(ctx, h.cfg.JobID)
	return err == nil && j.State == vault.JobPaused && j.Owner == h.cfg.Owner
}

// progress returns the reporter work calls: live state to OnProgress, and a
// throttled, ownership-fenced write to the job row.
func (h *leaseHolder) progress(ctx context.Context) func(Progress) {
	return func(p Progress) {
		if h.cfg.OnProgress != nil {
			h.cfg.OnProgress(p)
		}
		h.mu.Lock()
		h.last = p
		due := time.Since(h.saved) >= h.cfg.SaveEvery
		if due {
			h.saved = time.Now()
		}
		h.mu.Unlock()
		if !due {
			return
		}
		if err := h.save(ctx, p); errors.Is(err, vault.ErrLeaseLost) {
			if h.pausedByRow(ctx) {
				h.cancel(ErrPaused)
				return
			}
			h.cancel(ErrLeaseLost)
		}
	}
}

func (h *leaseHolder) save(ctx context.Context, p Progress) error {
	return h.cfg.Store.SaveMigrationProgress(ctx, h.cfg.JobID, h.cfg.Owner, vault.MigrationProgress{
		FilesDone: p.FilesDone, FilesTotal: p.FilesTotal,
		BytesDone: p.BytesDone, BytesTotal: p.BytesTotal, Cursor: p.Current,
	})
}

// finish records the outcome and releases the lease. A lost lease or a pause
// writes nothing: the row already says so, or another instance owns it.
func (h *leaseHolder) finish(parent, runCtx context.Context, workErr error) error {
	ctx, cancel := context.WithTimeout(context.WithoutCancel(parent), 15*time.Second)
	defer cancel()
	cause := context.Cause(runCtx)
	if errors.Is(cause, ErrLeaseLost) {
		return cause
	}
	h.mu.Lock()
	last := h.last
	h.mu.Unlock()
	var result error
	switch {
	case errors.Is(cause, ErrPaused):
		result = ErrPaused
	case workErr == nil:
		last.Current = ""
		result = h.complete(ctx, last)
	case parent.Err() != nil:
		// Local shutdown or local pause: the row stays as the caller set it.
		result = workErr
	case h.pausedByRow(ctx):
		result = fmt.Errorf("%w (job left paused)", workErr) // both resumable; keep the pause
	default:
		_ = h.save(ctx, last)
		result = errors.Join(workErr, h.cfg.Store.SetJobState(ctx, h.cfg.JobID, h.cfg.Owner, vault.JobFailed, PublicSummary(workErr)))
	}
	_ = h.cfg.Store.ReleaseLease(ctx, h.cfg.JobID, h.cfg.Owner)
	return result
}

// complete writes the final progress and the completed state, both fenced.
func (h *leaseHolder) complete(ctx context.Context, last Progress) error {
	if err := h.save(ctx, last); err != nil {
		if h.pausedByRow(ctx) {
			return ErrPaused // paused at the finish line: a resume completes it
		}
		return err
	}
	return h.cfg.Store.SetJobState(ctx, h.cfg.JobID, h.cfg.Owner, vault.JobCompleted, "")
}
