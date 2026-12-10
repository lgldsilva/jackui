package main

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/lgldsilva/jackui/internal/encmigrate"
	"github.com/lgldsilva/jackui/internal/vault"
)

// launch runs job in the background unless this instance already runs it.
// The lease decides whether it really runs: a job another live instance holds
// returns at once.
func (r *migrationRunner) launch(job vault.Job) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if _, running := r.live[job.ID]; running || r.base.Err() != nil {
		return
	}
	ctx, cancel := context.WithCancel(r.base)
	lm := &liveMigration{cancel: cancel, done: make(chan struct{})}
	r.live[job.ID] = lm
	r.wg.Add(1)
	go func() {
		defer r.wg.Done()
		defer func() {
			r.mu.Lock()
			delete(r.live, job.ID)
			r.mu.Unlock()
			cancel()
			close(lm.done)
		}()
		r.run(ctx, job, lm)
	}()
}

// run owns one job while it holds the lease.
func (r *migrationRunner) run(ctx context.Context, job vault.Job, lm *liveMigration) {
	cfg := encmigrate.LeaseConfig{Store: r.store, JobID: job.ID, Owner: r.owner, TTL: r.ttl,
		OnProgress: func(p encmigrate.Progress) {
			lm.mu.Lock()
			lm.last = p
			lm.mu.Unlock()
			if r.onProgress != nil {
				r.onProgress(ctx)
			}
		}}
	err := encmigrate.RunLeased(ctx, cfg, func(ctx context.Context, progress func(encmigrate.Progress)) error {
		m, ok := encryptedMountByName(r.mounts(), job.MountName)
		if !ok {
			return fmt.Errorf("mount %q is no longer configured as encrypted", job.MountName)
		}
		ns, key, _, err := r.resolver.NamespaceFor(job.MountName)
		if err != nil {
			return err
		}
		return encmigrate.Run(ctx, ns, m.Path, key, progress)
	})
	switch {
	case err == nil:
		logMigration("[INFO] migration of mount %q completed", job.MountName)
	case errors.Is(err, encmigrate.ErrLeaseHeld), errors.Is(err, encmigrate.ErrPaused),
		errors.Is(err, context.Canceled):
	default:
		logMigration("[WARN] migration of mount %q: %v", job.MountName, err)
	}
}

// stopLocal cancels this instance's run of job and waits up to d for it.
func (r *migrationRunner) stopLocal(id string, d time.Duration) {
	r.mu.Lock()
	lm := r.live[id]
	r.mu.Unlock()
	if lm == nil {
		return
	}
	lm.cancel()
	select {
	case <-lm.done:
	case <-time.After(d):
	}
}

// Sweep (re)launches every running migration: the lease decides which
// instance runs it, so a job whose holder crashed resumes here once its lease
// expired.
func (r *migrationRunner) Sweep(ctx context.Context) error {
	jobs, err := r.store.Jobs(ctx, vault.JobMigration)
	if err != nil {
		return err
	}
	for _, j := range jobs {
		if j.State == vault.JobRunning {
			r.launch(j)
		}
	}
	return nil
}

// sweepLoop runs Sweep at boot and then every `every` until shutdown.
func (r *migrationRunner) sweepLoop(every time.Duration) {
	t := time.NewTicker(every)
	defer t.Stop()
	for {
		sctx, cancel := context.WithTimeout(r.base, every)
		if err := r.Sweep(sctx); err != nil && r.base.Err() == nil {
			logMigration("[WARN] migration sweep: %v", err)
		}
		cancel()
		select {
		case <-r.base.Done():
			return
		case <-t.C:
		}
	}
}

// Shutdown cancels the local runs (their rows stay running, leases released)
// so the next boot resumes at once, and waits for them.
func (r *migrationRunner) Shutdown() {
	// Cancel under r.mu: launch checks base and calls wg.Add under it too, so
	// no run can be added after Wait has started.
	r.mu.Lock()
	r.stop()
	r.mu.Unlock()
	r.wg.Wait()
}

// Wait blocks until every local run returned (tests).
func (r *migrationRunner) Wait() { r.wg.Wait() }

// wireMigration builds the migration runner and starts its sweep, which also
// resumes at boot the migrations a previous process left running.
func wireMigration(deps *appDeps, resolver *atrestStorageResolver) *migrationRunner {
	r := newMigrationRunner(deps.vaultStore, resolver, deps.cfg.MountsSnapshot)
	go r.sweepLoop(migrationSweepEvery)
	deps.addCleanup(r.Shutdown)
	return r
}
