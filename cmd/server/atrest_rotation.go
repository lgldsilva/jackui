package main

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"log"
	"os"
	"sync"
	"time"

	"github.com/lgldsilva/jackui/internal/atrestfs"
	"github.com/lgldsilva/jackui/internal/config"
	"github.com/lgldsilva/jackui/internal/vault"
)

// Rotation lease timing: the runner renews well inside the TTL, so a crashed
// instance's job is taken over about a minute later.
const (
	rotationLeaseTTL   = time.Minute
	rotationLeaseRenew = 20 * time.Second
	rotationSaveEvery  = time.Second
	// rotationSweepEvery is how often every instance re-reads the rotation
	// jobs (Sweep): it fences mounts another instance started rotating,
	// relaunches running jobs whose runner died and unfences finished ones.
	rotationSweepEvery = 10 * time.Second
	// rotationSettle is how long a runner waits after taking the lease and
	// before touching the tree: longer than a sweep period, so every other
	// live instance has fenced the mount and retired its namespace by then.
	rotationSettle = 2*rotationSweepEvery + 5*time.Second
)

var (
	// ErrRotationMountBusy refuses a rotation while torrents still read or
	// write the mount through the old key (adapters cache names and keys).
	ErrRotationMountBusy = errors.New("mount has active torrents; pause or archive them first")
	// ErrRotationMigrating refuses a rotation while a migration walks the mount.
	ErrRotationMigrating = errors.New("a migration is running on this mount")
)

// rotationStore is the slice of vault.Store the runner needs.
type rotationStore interface {
	BeginRotation(ctx context.Context, mountName string) (vault.Job, error)
	RotationKeys(ctx context.Context, mountName string) (current, next []byte, err error)
	CompleteRotation(ctx context.Context, jobID, owner string) error
	Job(ctx context.Context, id string) (vault.Job, error)
	Jobs(ctx context.Context, kind string) ([]vault.Job, error)
	AcquireLease(ctx context.Context, id, owner string, ttl time.Duration) error
	ReleaseLease(ctx context.Context, id, owner string) error
	SetProgress(ctx context.Context, id, owner string, done, total int64) error
	SetJobState(ctx context.Context, id, owner, state, lastError string) error
	RequestPause(ctx context.Context, id string) error
	RequestResume(ctx context.Context, id string) error
	Audit(ctx context.Context, ev vault.AuditEvent) error
}

// rotationRunner runs scope-key rotations. While a rotation is active
// (running, paused or failed midway) its mount is fenced: the tree holds a mix
// of both keys, so every at-rest access to it is refused until completion.
type rotationRunner struct {
	store    rotationStore
	resolver *atrestStorageResolver
	owner    string
	// busy reports whether torrents still use the mount; nil = never busy.
	busy func(ctx context.Context, mountPath string) (bool, error)
	// migrating reports a migration running on the mount; nil = never.
	migrating func(mount string) bool

	// settle is rotationSettle (tests shorten it).
	settle time.Duration

	startMu sync.Mutex // one Start at a time (fence/unfence decisions)

	mu       sync.Mutex
	cancels  map[string]context.CancelFunc // by job id, for local pause
	starting map[string]int                // mounts inside Start (Sweep must not unfence them)
	wg       sync.WaitGroup
}

func newRotationRunner(store rotationStore, resolver *atrestStorageResolver) *rotationRunner {
	return &rotationRunner{store: store, resolver: resolver, owner: instanceID(), settle: rotationSettle,
		cancels: map[string]context.CancelFunc{}, starting: map[string]int{}}
}

// instanceID names this process as a lease owner.
func instanceID() string {
	host, _ := os.Hostname()
	var b [6]byte
	_, _ = rand.Read(b[:])
	return fmt.Sprintf("%s-%d-%s", host, os.Getpid(), hex.EncodeToString(b[:]))
}

// Start begins (or restarts a failed) rotation of mount, fences it and runs
// the job in the background.
func (r *rotationRunner) Start(ctx context.Context, mount string, actor int64) (vault.Job, error) {
	m, ok := encryptedMountByName(r.resolver.mounts(), mount)
	if !ok {
		return vault.Job{}, fmt.Errorf("mount %q is not configured as encrypted", mount)
	}
	r.startMu.Lock()
	defer r.startMu.Unlock()
	r.markStarting(mount, 1)
	defer r.markStarting(mount, -1)
	// Block BEFORE the checks so no new writer opens the mount after them;
	// writers already holding it are retired only once the rotation began.
	already := r.resolver.Block(mount)
	job, err := r.begin(ctx, m)
	if err != nil {
		if !already && !r.rotationActive(ctx, mount) {
			r.resolver.Unfence(mount)
		}
		return vault.Job{}, err
	}
	r.resolver.Fence(mount)
	r.audit(ctx, vault.AuditRotationStart, actor, job)
	r.launch(job)
	return job, nil
}

// rotationActive reports an unfinished rotation of mount in the database (one
// another instance began and this one has not swept yet). Unknown = active:
// keeping a fence is safe, lifting a needed one is not.
func (r *rotationRunner) rotationActive(ctx context.Context, mount string) bool {
	jobs, err := r.store.Jobs(ctx, vault.JobRotation)
	if err != nil {
		return true
	}
	for _, j := range jobs {
		if j.MountName == mount && j.Active() {
			return true
		}
	}
	return false
}

// begin refuses a mount in use, then records the rotation (next key + job).
func (r *rotationRunner) begin(ctx context.Context, m config.ExternalMount) (vault.Job, error) {
	if err := r.checkIdle(ctx, m); err != nil {
		return vault.Job{}, err
	}
	return r.store.BeginRotation(ctx, m.Name)
}

// checkIdle refuses a mount with a running migration or an active torrent.
func (r *rotationRunner) checkIdle(ctx context.Context, m config.ExternalMount) error {
	if r.migrating != nil && r.migrating(m.Name) {
		return ErrRotationMigrating
	}
	if r.busy == nil {
		return nil
	}
	busy, err := r.busy(ctx, m.Path)
	if err != nil {
		return err
	}
	if busy {
		return ErrRotationMountBusy
	}
	return nil
}

// Pause stops a running rotation. The mount stays fenced.
func (r *rotationRunner) Pause(ctx context.Context, id string, actor int64) (vault.Job, error) {
	if err := r.store.RequestPause(ctx, id); err != nil {
		return vault.Job{}, err
	}
	r.mu.Lock()
	if cancel, ok := r.cancels[id]; ok {
		cancel()
	}
	r.mu.Unlock()
	job, err := r.store.Job(ctx, id)
	if err == nil {
		r.audit(ctx, vault.AuditRotationPause, actor, job)
	}
	return job, err
}

// Resume continues a paused or failed rotation.
func (r *rotationRunner) Resume(ctx context.Context, id string, actor int64) (vault.Job, error) {
	if err := r.store.RequestResume(ctx, id); err != nil {
		return vault.Job{}, err
	}
	job, err := r.store.Job(ctx, id)
	if err != nil {
		return vault.Job{}, err
	}
	r.audit(ctx, vault.AuditRotationResume, actor, job)
	r.launch(job)
	return job, nil
}

// Job returns one rotation job.
func (r *rotationRunner) Job(ctx context.Context, id string) (vault.Job, error) {
	job, err := r.store.Job(ctx, id)
	if err == nil && job.Kind != vault.JobRotation {
		return vault.Job{}, vault.ErrJobNotFound
	}
	return job, err
}

// Sweep reconciles this instance with the rotation jobs in the database (at
// boot, then every rotationSweepEvery): every unfinished rotation fences its
// mount here (retiring the cached namespace), a running one is (re)launched —
// the lease decides which instance really runs it, so a job whose runner died
// is picked up once its lease expires — and a mount fenced here whose job
// finished elsewhere is unfenced, so the next access loads the new key.
func (r *rotationRunner) Sweep(ctx context.Context) error {
	// A fence set after this read began may belong to a job the snapshot
	// does not show yet: only older fences can be proven stale.
	readAt := time.Now()
	jobs, err := r.store.Jobs(ctx, vault.JobRotation)
	if err != nil {
		return err
	}
	active := map[string]bool{}
	for _, j := range jobs {
		if j.State == vault.JobCompleted {
			r.resolver.RetireIfLoadedBefore(j.MountName, j.UpdatedAt)
		}
		if !j.Active() {
			continue
		}
		active[j.MountName] = true
		r.resolver.Fence(j.MountName)
		if j.State == vault.JobRunning {
			r.launch(j)
		}
	}
	for mount, at := range r.resolver.Fenced() {
		if !active[mount] && at.Before(readAt) && !r.isStarting(mount) {
			r.resolver.Unfence(mount)
		}
	}
	return nil
}

// Recover is the boot-time Sweep.
func (r *rotationRunner) Recover(ctx context.Context) error { return r.Sweep(ctx) }

// sweepLoop runs Sweep until ctx ends.
func (r *rotationRunner) sweepLoop(ctx context.Context, every time.Duration) {
	t := time.NewTicker(every)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		}
		sctx, cancel := context.WithTimeout(ctx, every)
		if err := r.Sweep(sctx); err != nil {
			log.Printf("[WARN] rotation sweep: %v", err)
		}
		cancel()
	}
}

func (r *rotationRunner) markStarting(mount string, delta int) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.starting[mount] += delta; r.starting[mount] <= 0 {
		delete(r.starting, mount)
	}
}

func (r *rotationRunner) isStarting(mount string) bool {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.starting[mount] > 0
}

// Wait blocks until every runner goroutine returned (tests, shutdown).
func (r *rotationRunner) Wait() { r.wg.Wait() }

// launch runs job in the background unless this process already runs it.
func (r *rotationRunner) launch(job vault.Job) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if _, running := r.cancels[job.ID]; running {
		return
	}
	ctx, cancel := context.WithCancel(context.Background())
	r.cancels[job.ID] = cancel
	r.wg.Add(1)
	go func() {
		defer r.wg.Done()
		defer func() {
			r.mu.Lock()
			delete(r.cancels, job.ID)
			r.mu.Unlock()
			cancel()
		}()
		r.run(ctx, job)
	}()
}

// run owns one job until it completes, pauses, fails or loses its lease.
func (r *rotationRunner) run(ctx context.Context, job vault.Job) {
	if err := r.store.AcquireLease(ctx, job.ID, r.owner, rotationLeaseTTL); err != nil {
		log.Printf("[WARN] rotation %s: %v", job.MountName, err)
		return
	}
	ctx, stop := context.WithCancel(ctx)
	defer stop()
	go r.keepLease(ctx, stop, job.ID)
	err := r.rotate(ctx, job)
	r.finish(job, err)
}

// keepLease renews the lease and watches for a pause requested through the
// database (another instance's admin call); either ends the run.
func (r *rotationRunner) keepLease(ctx context.Context, stop context.CancelFunc, id string) {
	t := time.NewTicker(rotationLeaseRenew)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		}
		if err := r.store.AcquireLease(ctx, id, r.owner, rotationLeaseTTL); err != nil {
			stop()
			return
		}
		if j, err := r.store.Job(ctx, id); err == nil && j.State != vault.JobRunning {
			stop()
			return
		}
	}
}

// rotate rewrites the tree from the current key to the next one.
func (r *rotationRunner) rotate(ctx context.Context, job vault.Job) error {
	m, ok := encryptedMountByName(r.resolver.mounts(), job.MountName)
	if !ok {
		return fmt.Errorf("mount %q is no longer configured as encrypted", job.MountName)
	}
	if err := sleepCtx(ctx, r.settle); err != nil {
		return err
	}
	// Re-check after the settle: a download another instance started before
	// it swept the fence is visible in the shared database by now. The job
	// fails (mount stays fenced) and an admin resumes it once the mount idles.
	if err := r.checkIdle(ctx, m); err != nil {
		return err
	}
	cur, next, err := r.store.RotationKeys(ctx, job.MountName)
	if err != nil {
		return err
	}
	defer clear(cur)
	defer clear(next)
	rot, err := atrestfs.NewRotation(m.Path, cur, next)
	if err != nil {
		return err
	}
	total, err := rot.CountFiles(ctx)
	if err != nil {
		return err
	}
	p := &rotationProgress{runner: r, job: job, total: total}
	rot.OnFile = func(string) { p.tick(ctx) }
	if err := rot.Run(ctx); err != nil {
		return err
	}
	return r.store.CompleteRotation(context.WithoutCancel(ctx), job.ID, r.owner)
}

// finish records the outcome. Completion lifts the fence and drops the cached
// namespace so the next access opens the mount with the new key.
func (r *rotationRunner) finish(job vault.Job, err error) {
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	switch {
	case err == nil:
		r.resolver.Unfence(job.MountName)
		r.audit(ctx, vault.AuditRotationDone, 0, job)
		log.Printf("[INFO] rotation of mount %q completed", job.MountName)
		return
	case errors.Is(err, context.Canceled):
		// Paused (locally or through the database) or lease lost: the state row
		// already says so, or another instance owns the job now.
	default:
		log.Printf("[ERROR] rotation of mount %q: %v", job.MountName, err)
		if serr := r.store.SetJobState(ctx, job.ID, r.owner, vault.JobFailed, err.Error()); serr == nil {
			r.audit(ctx, vault.AuditRotationFail, 0, job)
		}
	}
	_ = r.store.ReleaseLease(ctx, job.ID, r.owner)
}

func (r *rotationRunner) audit(ctx context.Context, action string, actor int64, job vault.Job) {
	if err := r.store.Audit(ctx, vault.AuditEvent{
		Action: action, ActorUserID: actor, MountName: job.MountName, SubjectID: job.ID,
	}); err != nil {
		log.Printf("[WARN] at-rest audit %s: %v", action, err)
	}
}

// rotationProgress throttles progress writes to one per rotationSaveEvery.
type rotationProgress struct {
	runner *rotationRunner
	job    vault.Job
	total  int64
	done   int64
	saved  time.Time
}

func (p *rotationProgress) tick(ctx context.Context) {
	p.done++
	if time.Since(p.saved) < rotationSaveEvery && p.done < p.total {
		return
	}
	p.saved = time.Now()
	if err := p.runner.store.SetProgress(ctx, p.job.ID, p.runner.owner, p.done, p.total); err != nil &&
		!errors.Is(err, context.Canceled) {
		log.Printf("[WARN] rotation %s progress: %v", p.job.MountName, err)
	}
}

func logRotationRecover(err error) { log.Printf("[ERROR] rotation recovery: %v", err) }

// sleepCtx waits d or until ctx ends.
func sleepCtx(ctx context.Context, d time.Duration) error {
	if d <= 0 {
		return ctx.Err()
	}
	t := time.NewTimer(d)
	defer t.Stop()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-t.C:
		return nil
	}
}
