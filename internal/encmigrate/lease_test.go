package encmigrate

import (
	"context"
	"errors"
	"sync"
	"testing"
	"time"

	"github.com/lgldsilva/jackui/internal/vault"
)

// fakeJobs is an in-memory job row with the vault lease semantics.
type fakeJobs struct {
	mu       sync.Mutex
	owner    string
	until    time.Time
	state    string
	lastErr  string
	saved    []vault.MigrationProgress
	released int
	acquires int

	acquireErr error // returned by every AcquireLease when set
	hang       bool  // renewals (not the first acquire) block until ctx ends
	saveLost   bool  // SaveMigrationProgress reports a lost lease
}

func newFakeJobs() *fakeJobs { return &fakeJobs{state: vault.JobRunning} }

func (f *fakeJobs) AcquireLease(ctx context.Context, _, owner string, ttl time.Duration) error {
	f.mu.Lock()
	f.acquires++
	hang := f.hang && f.acquires > 1
	f.mu.Unlock()
	if hang {
		<-ctx.Done()
		return ctx.Err()
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.acquireErr != nil {
		return f.acquireErr
	}
	if f.state != vault.JobRunning || (f.owner != "" && f.owner != owner && time.Now().Before(f.until)) {
		return vault.ErrLeaseLost
	}
	f.owner, f.until = owner, time.Now().Add(ttl)
	return nil
}

func (f *fakeJobs) ReleaseLease(_ context.Context, _, owner string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.owner == owner {
		f.owner, f.until = "", time.Time{}
		f.released++
	}
	return nil
}

func (f *fakeJobs) SetJobState(_ context.Context, _, owner, state, lastError string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.owner != owner {
		return vault.ErrLeaseLost
	}
	f.state, f.lastErr = state, lastError
	return nil
}

func (f *fakeJobs) SaveMigrationProgress(_ context.Context, _, owner string, p vault.MigrationProgress) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.saveLost || f.owner != owner || f.state != vault.JobRunning {
		return vault.ErrLeaseLost
	}
	f.saved = append(f.saved, p)
	return nil
}

func (f *fakeJobs) Job(context.Context, string) (vault.Job, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return vault.Job{State: f.state, Owner: f.owner}, nil
}

func (f *fakeJobs) set(fn func(*fakeJobs)) {
	f.mu.Lock()
	defer f.mu.Unlock()
	fn(f)
}

// jobRow is a lock-free copy of the fake row for assertions.
type jobRow struct {
	owner, state, lastErr string
	saved                 []vault.MigrationProgress
	released              int
}

func (f *fakeJobs) snapshot() jobRow {
	f.mu.Lock()
	defer f.mu.Unlock()
	return jobRow{owner: f.owner, state: f.state, lastErr: f.lastErr,
		saved: append([]vault.MigrationProgress(nil), f.saved...), released: f.released}
}

func leaseCfg(store JobStore) LeaseConfig {
	return LeaseConfig{Store: store, JobID: "job", Owner: "me", TTL: 300 * time.Millisecond,
		Renew: 30 * time.Millisecond, SaveEvery: time.Nanosecond}
}

// blockUntilDone is a work body that waits for its context.
func blockUntilDone(ctx context.Context, _ func(Progress)) error {
	<-ctx.Done()
	return ctx.Err()
}

func TestLeaseConfigDefaults(t *testing.T) {
	if _, err := (LeaseConfig{}).withDefaults(); err == nil {
		t.Fatal("an empty config was accepted")
	}
	got, err := LeaseConfig{Store: newFakeJobs(), JobID: "j", Owner: "o", Renew: time.Hour}.withDefaults()
	if err != nil {
		t.Fatal(err)
	}
	if got.TTL != DefaultLeaseTTL || got.Renew != DefaultLeaseTTL/3 || got.SaveEvery != defaultSaveEvery {
		t.Fatalf("defaults = %+v", got)
	}
	if err := RunLeased(context.Background(), LeaseConfig{}, blockUntilDone); err == nil {
		t.Fatal("RunLeased accepted an empty config")
	}
}

func TestRunLeasedCompletesAndRecordsProgress(t *testing.T) {
	store := newFakeJobs()
	var live []Progress
	cfg := leaseCfg(store)
	cfg.OnProgress = func(p Progress) { live = append(live, p) }
	err := RunLeased(context.Background(), cfg, func(_ context.Context, progress func(Progress)) error {
		progress(Progress{FilesTotal: 2, BytesTotal: 10, Current: "a"})
		progress(Progress{FilesTotal: 2, FilesDone: 2, BytesTotal: 10, BytesDone: 10, Current: "b"})
		return nil
	})
	if err != nil {
		t.Fatalf("RunLeased: %v", err)
	}
	got := store.snapshot()
	if got.state != vault.JobCompleted || got.owner != "" || got.released != 1 {
		t.Fatalf("row = %+v", got)
	}
	final := got.saved[len(got.saved)-1]
	if final.FilesDone != 2 || final.BytesDone != 10 || final.Cursor != "" {
		t.Fatalf("final progress = %+v", final)
	}
	if len(live) != 2 {
		t.Fatalf("live progress = %d reports", len(live))
	}
}

func TestRunLeasedRefusesAHeldLease(t *testing.T) {
	store := newFakeJobs()
	store.set(func(f *fakeJobs) { f.owner, f.until = "other", time.Now().Add(time.Hour) })
	called := false
	err := RunLeased(context.Background(), leaseCfg(store), func(context.Context, func(Progress)) error {
		called = true
		return nil
	})
	if !errors.Is(err, ErrLeaseHeld) || called {
		t.Fatalf("held lease: err=%v called=%v", err, called)
	}
	store.set(func(f *fakeJobs) { f.owner, f.acquireErr = "", errors.New("db down") })
	if err := RunLeased(context.Background(), leaseCfg(store), blockUntilDone); err == nil || errors.Is(err, ErrLeaseHeld) {
		t.Fatalf("acquire failure = %v", err)
	}
}

func TestRunLeasedRecordsAFailure(t *testing.T) {
	store := newFakeJobs()
	boom := errors.New("open /srv/secret/path: disk full")
	err := RunLeased(context.Background(), leaseCfg(store), func(_ context.Context, progress func(Progress)) error {
		progress(Progress{FilesTotal: 1, Current: "x"})
		return boom
	})
	if !errors.Is(err, boom) {
		t.Fatalf("err = %v", err)
	}
	if got := store.snapshot(); got.state != vault.JobFailed || got.lastErr != "migration failed; see the server log" || got.released != 1 {
		t.Fatalf("row = %+v", got)
	}
}

func TestRunLeasedStopsOnAPauseFromTheRow(t *testing.T) {
	store := newFakeJobs()
	go func() {
		time.Sleep(50 * time.Millisecond)
		store.set(func(f *fakeJobs) { f.state = vault.JobPaused })
	}()
	err := RunLeased(context.Background(), leaseCfg(store), blockUntilDone)
	if !errors.Is(err, ErrPaused) {
		t.Fatalf("err = %v, want ErrPaused", err)
	}
	if got := store.snapshot(); got.state != vault.JobPaused || got.owner != "" {
		t.Fatalf("row = %+v", got)
	}
}

func TestRunLeasedStopsWhenTheLeaseIsTaken(t *testing.T) {
	store := newFakeJobs()
	go func() {
		time.Sleep(50 * time.Millisecond)
		store.set(func(f *fakeJobs) { f.owner, f.until = "thief", time.Now().Add(time.Hour) })
	}()
	err := RunLeased(context.Background(), leaseCfg(store), blockUntilDone)
	if !errors.Is(err, ErrLeaseLost) {
		t.Fatalf("err = %v, want ErrLeaseLost", err)
	}
	if got := store.snapshot(); got.owner != "thief" || got.state != vault.JobRunning {
		t.Fatalf("the loser wrote over the new owner: %+v", got)
	}
}

// A database that stops answering must stop the run by the local deadline,
// before the database-side lease could expire and another runner start.
func TestRunLeasedStopsAtTheLocalDeadline(t *testing.T) {
	store := newFakeJobs()
	store.set(func(f *fakeJobs) { f.hang = true })
	cfg := leaseCfg(store)
	start := time.Now()
	err := RunLeased(context.Background(), cfg, blockUntilDone)
	if !errors.Is(err, ErrLeaseLost) {
		t.Fatalf("err = %v, want ErrLeaseLost", err)
	}
	if took := time.Since(start); took > cfg.TTL+200*time.Millisecond {
		t.Fatalf("stopped after %v, TTL %v", took, cfg.TTL)
	}
}

func TestRunLeasedStopsWhenAProgressWriteIsFenced(t *testing.T) {
	store := newFakeJobs()
	store.set(func(f *fakeJobs) { f.saveLost = true })
	err := RunLeased(context.Background(), leaseCfg(store), func(ctx context.Context, progress func(Progress)) error {
		progress(Progress{FilesTotal: 1})
		<-ctx.Done()
		return ctx.Err()
	})
	if !errors.Is(err, ErrLeaseLost) {
		t.Fatalf("err = %v, want ErrLeaseLost", err)
	}
}

func TestRunLeasedLocalCancelLeavesTheRow(t *testing.T) {
	store := newFakeJobs()
	ctx, cancel := context.WithCancel(context.Background())
	go func() {
		time.Sleep(40 * time.Millisecond)
		cancel()
	}()
	err := RunLeased(ctx, leaseCfg(store), blockUntilDone)
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("err = %v", err)
	}
	if got := store.snapshot(); got.state != vault.JobRunning || got.owner != "" || got.released != 1 {
		t.Fatalf("row = %+v (a shutdown must leave the job running and the lease free)", got)
	}
}

func TestRenewPastTheDeadlineIsLost(t *testing.T) {
	h := &leaseHolder{cfg: leaseCfg(newFakeJobs()), deadline: time.Now().Add(-time.Second)}
	if err := h.renew(context.Background()); !errors.Is(err, ErrLeaseLost) {
		t.Fatalf("renew past the deadline = %v", err)
	}
}

// A pause stops the holder at its next progress write, long before the next
// renewal would notice it.
func TestRunLeasedStopsOnAPauseAtTheNextProgressWrite(t *testing.T) {
	store := newFakeJobs()
	cfg := leaseCfg(store)
	cfg.Renew = time.Hour
	cfg.TTL = 2 * time.Hour
	err := RunLeased(context.Background(), cfg, func(ctx context.Context, progress func(Progress)) error {
		progress(Progress{FilesDone: 1})
		store.set(func(f *fakeJobs) { f.state = vault.JobPaused })
		progress(Progress{FilesDone: 2})
		<-ctx.Done()
		return ctx.Err()
	})
	if !errors.Is(err, ErrPaused) {
		t.Fatalf("err = %v, want ErrPaused", err)
	}
	if got := store.snapshot(); got.state != vault.JobPaused || got.owner != "" || len(got.saved) != 1 {
		t.Fatalf("row = %+v", got)
	}
}

// Work that finishes just as the job is paused leaves it paused, not failed.
func TestRunLeasedPausedAtTheFinishLine(t *testing.T) {
	store := newFakeJobs()
	cfg := leaseCfg(store)
	cfg.Renew = time.Hour
	cfg.TTL = 2 * time.Hour
	err := RunLeased(context.Background(), cfg, func(context.Context, func(Progress)) error {
		store.set(func(f *fakeJobs) { f.state = vault.JobPaused })
		return nil
	})
	if !errors.Is(err, ErrPaused) {
		t.Fatalf("err = %v, want ErrPaused", err)
	}
	if got := store.snapshot(); got.state != vault.JobPaused {
		t.Fatalf("row = %+v", got)
	}
}

// Work that fails after a pause landed (but before the holder noticed)
// leaves the job paused, not failed.
func TestRunLeasedFailureAfterAPauseKeepsThePause(t *testing.T) {
	store := newFakeJobs()
	cfg := leaseCfg(store)
	cfg.Renew = time.Hour
	cfg.TTL = 2 * time.Hour
	boom := errors.New("disk full")
	err := RunLeased(context.Background(), cfg, func(context.Context, func(Progress)) error {
		store.set(func(f *fakeJobs) { f.state = vault.JobPaused })
		return boom
	})
	if !errors.Is(err, boom) {
		t.Fatalf("err = %v", err)
	}
	if got := store.snapshot(); got.state != vault.JobPaused || got.owner != "" {
		t.Fatalf("row = %+v", got)
	}
}
