package vault

import (
	"bytes"
	"context"
	"errors"
	"testing"
	"time"
)

func TestRotationLifecycle(t *testing.T) {
	store, scope := shareFixture(t)
	ctx := context.Background()
	if _, err := store.GrantShare(ctx, newShare(scope, 2, item(1), true)); err != nil {
		t.Fatal(err)
	}
	_, before, err := store.Scope(ctx, "Media")
	if err != nil {
		t.Fatal(err)
	}
	job, err := store.BeginRotation(ctx, "Media")
	if err != nil {
		t.Fatal(err)
	}
	if job.Kind != JobRotation || job.State != JobRunning || job.MountName != "Media" || !job.Active() {
		t.Fatalf("job = %+v", job)
	}
	if _, err := store.BeginRotation(ctx, "Media"); !errors.Is(err, ErrJobActive) {
		t.Fatalf("second begin: err = %v", err)
	}
	cur, next, err := store.RotationKeys(ctx, "Media")
	if err != nil || !bytes.Equal(cur, before) || bytes.Equal(next, before) {
		t.Fatalf("RotationKeys: %v", err)
	}
	// Only the lease owner writes progress and completes.
	if err := store.SetProgress(ctx, job.ID, "a", 1, 3); !errors.Is(err, ErrLeaseLost) {
		t.Fatalf("progress without lease: err = %v", err)
	}
	if err := store.AcquireLease(ctx, job.ID, "a", time.Minute); err != nil {
		t.Fatal(err)
	}
	if err := store.AcquireLease(ctx, job.ID, "b", time.Minute); !errors.Is(err, ErrLeaseLost) {
		t.Fatalf("stolen lease: err = %v", err)
	}
	if err := store.SetProgress(ctx, job.ID, "a", 2, 3); err != nil {
		t.Fatal(err)
	}
	if err := store.CompleteRotation(ctx, job.ID, "b"); !errors.Is(err, ErrLeaseLost) {
		t.Fatalf("complete by non-owner: err = %v", err)
	}
	if _, after, _ := store.Scope(ctx, "Media"); !bytes.Equal(after, before) {
		t.Fatal("a refused completion swapped the key")
	}
	if err := store.CompleteRotation(ctx, job.ID, "a"); err != nil {
		t.Fatal(err)
	}
	_, after, err := store.Scope(ctx, "Media")
	if err != nil || !bytes.Equal(after, next) {
		t.Fatalf("the next key is not current: %v", err)
	}
	if _, _, err := store.RotationKeys(ctx, "Media"); !errors.Is(err, ErrNoRotation) {
		t.Fatalf("keys after completion: err = %v", err)
	}
	done, err := store.Job(ctx, job.ID)
	if err != nil || done.State != JobCompleted || done.FilesDone != 3 || done.Active() {
		t.Fatalf("completed job = %+v, %v", done, err)
	}
	// The recipient's wrap now opens to the NEW key.
	bob, _ := store.Identity(ctx, 2)
	wrapped, _ := store.RecipientWrap(ctx, scope.ID, 2)
	if got, err := bob.UnwrapScopeKey(wrapped); err != nil || !bytes.Equal(got, next) {
		t.Fatalf("recipient wrap not rotated: %v", err)
	}
	if err := store.BootCheck(ctx, []string{"Media"}); err != nil {
		t.Fatalf("boot after rotation: %v", err)
	}
	// A completed rotation can be started again (a new key).
	again, err := store.BeginRotation(ctx, "Media")
	if err != nil || again.State != JobRunning {
		t.Fatalf("new rotation: %+v %v", again, err)
	}
}

func TestRotationPauseResumeAndFailedRestartKeepsTheNextKey(t *testing.T) {
	store, _ := shareFixture(t)
	ctx := context.Background()
	job, err := store.BeginRotation(ctx, "Media")
	if err != nil {
		t.Fatal(err)
	}
	_, next, _ := store.RotationKeys(ctx, "Media")
	if err := store.RequestResume(ctx, job.ID); !errors.Is(err, ErrJobState) {
		t.Fatalf("resume a running job: err = %v", err)
	}
	if err := store.RequestPause(ctx, job.ID); err != nil {
		t.Fatal(err)
	}
	if err := store.RequestPause(ctx, job.ID); !errors.Is(err, ErrJobState) {
		t.Fatalf("pause twice: err = %v", err)
	}
	if err := store.RequestResume(ctx, job.ID); err != nil {
		t.Fatal(err)
	}
	if err := store.AcquireLease(ctx, job.ID, "a", time.Minute); err != nil {
		t.Fatal(err)
	}
	if err := store.SetProgress(ctx, job.ID, "a", 4, 9); err != nil {
		t.Fatal(err)
	}
	if err := store.SetJobState(ctx, job.ID, "a", JobFailed, "disk full"); err != nil {
		t.Fatal(err)
	}
	if err := store.ReleaseLease(ctx, job.ID, "a"); err != nil {
		t.Fatal(err)
	}
	failed, _ := store.Job(ctx, job.ID)
	if failed.State != JobFailed || failed.LastError != "disk full" || failed.Owner != "" || !failed.Active() {
		t.Fatalf("failed job = %+v", failed)
	}
	// Restarting a failed rotation keeps the half-written next key and progress.
	restarted, err := store.BeginRotation(ctx, "Media")
	if err != nil {
		t.Fatal(err)
	}
	if restarted.FilesDone != 4 || restarted.LastError != "" {
		t.Fatalf("restarted = %+v", restarted)
	}
	if _, same, _ := store.RotationKeys(ctx, "Media"); !bytes.Equal(same, next) {
		t.Fatal("restart replaced the next key: the half-rotated tree would be lost")
	}
	jobs, err := store.Jobs(ctx, JobRotation)
	if err != nil || len(jobs) != 1 {
		t.Fatalf("Jobs = %v, %v", jobs, err)
	}
}

func TestRotationLeaseExpiresAndCanBeTakenOver(t *testing.T) {
	store, _ := shareFixture(t)
	ctx := context.Background()
	job, err := store.BeginRotation(ctx, "Media")
	if err != nil {
		t.Fatal(err)
	}
	if err := store.AcquireLease(ctx, job.ID, "a", time.Millisecond); err != nil {
		t.Fatal(err)
	}
	time.Sleep(20 * time.Millisecond)
	if err := store.AcquireLease(ctx, job.ID, "b", time.Minute); err != nil {
		t.Fatalf("expired lease not taken over: %v", err)
	}
	if err := store.SetProgress(ctx, job.ID, "a", 1, 1); !errors.Is(err, ErrLeaseLost) {
		t.Fatalf("old owner still writes: err = %v", err)
	}
}

func TestRotationErrors(t *testing.T) {
	store, _ := shareFixture(t)
	ctx := context.Background()
	if _, err := store.BeginRotation(ctx, "Nope"); !errors.Is(err, ErrScopeMissing) {
		t.Fatalf("unknown mount: err = %v", err)
	}
	if _, _, err := store.RotationKeys(ctx, "Nope"); !errors.Is(err, ErrScopeMissing) {
		t.Fatalf("keys of unknown mount: err = %v", err)
	}
	if _, _, err := store.RotationKeys(ctx, "Media"); !errors.Is(err, ErrNoRotation) {
		t.Fatalf("keys without rotation: err = %v", err)
	}
	if _, err := store.Job(ctx, "missing"); !errors.Is(err, ErrJobNotFound) {
		t.Fatalf("unknown job: err = %v", err)
	}
	if err := store.CompleteRotation(ctx, "missing", "a"); !errors.Is(err, ErrJobNotFound) {
		t.Fatalf("complete unknown job: err = %v", err)
	}
	if err := store.RequestPause(ctx, "missing"); !errors.Is(err, ErrJobNotFound) {
		t.Fatalf("pause unknown job: err = %v", err)
	}
	if err := store.AcquireLease(ctx, "missing", "a", time.Minute); !errors.Is(err, ErrLeaseLost) {
		t.Fatalf("lease unknown job: err = %v", err)
	}
	_ = store.db.Close()
	for name, err := range map[string]error{
		"begin":    func() error { _, err := store.BeginRotation(ctx, "Media"); return err }(),
		"jobs":     func() error { _, err := store.Jobs(ctx, JobRotation); return err }(),
		"lease":    store.AcquireLease(ctx, "x", "a", time.Minute),
		"release":  store.ReleaseLease(ctx, "x", "a"),
		"progress": store.SetProgress(ctx, "x", "a", 1, 1),
	} {
		if err == nil {
			t.Fatalf("%s on a closed pool succeeded", name)
		}
	}
}
