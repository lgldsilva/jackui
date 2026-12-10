package vault

import (
	"context"
	"errors"
	"testing"
	"time"
)

// beginMigration creates the scope and the migration job of mount.
func beginMigration(t *testing.T, store *Store, mount string) Job {
	t.Helper()
	ctx := context.Background()
	if _, _, err := store.Scope(ctx, mount); err != nil {
		t.Fatal(err)
	}
	job, err := store.BeginMigration(ctx, mount)
	if err != nil {
		t.Fatalf("BeginMigration: %v", err)
	}
	return job
}

func TestBeginMigrationCreatesARunningUnownedJob(t *testing.T) {
	store, _ := testStore(t)
	job := beginMigration(t, store, "Media")
	if job.Kind != JobMigration || job.State != JobRunning || job.Owner != "" || job.MountName != "Media" {
		t.Fatalf("job = %+v", job)
	}
	got, err := store.MigrationJob(context.Background(), "Media")
	if err != nil || got.ID != job.ID {
		t.Fatalf("MigrationJob = %+v, %v", got, err)
	}
	if _, err := store.BeginMigration(context.Background(), "Media"); !errors.Is(err, ErrJobActive) {
		t.Fatalf("second begin = %v, want ErrJobActive", err)
	}
}

func TestBeginMigrationNeedsAScope(t *testing.T) {
	store, _ := testStore(t)
	if _, err := store.BeginMigration(context.Background(), "Nope"); !errors.Is(err, ErrScopeMissing) {
		t.Fatalf("err = %v, want ErrScopeMissing", err)
	}
	if _, err := store.MigrationJob(context.Background(), "Nope"); !errors.Is(err, ErrJobNotFound) {
		t.Fatalf("MigrationJob = %v, want ErrJobNotFound", err)
	}
}

// Progress is fenced on the lease and survives a pause; a completed job starts
// again from zero.
func TestMigrationProgressResumeAndRestart(t *testing.T) {
	store, _ := testStore(t)
	ctx := context.Background()
	job := beginMigration(t, store, "Media")
	p := MigrationProgress{FilesDone: 2, FilesTotal: 5, BytesDone: 20, BytesTotal: 50, Cursor: "a/b.mkv"}
	if err := store.SaveMigrationProgress(ctx, job.ID, "me", p); !errors.Is(err, ErrLeaseLost) {
		t.Fatalf("progress without the lease = %v", err)
	}
	if err := store.AcquireLease(ctx, job.ID, "me", time.Minute); err != nil {
		t.Fatal(err)
	}
	if err := store.SaveMigrationProgress(ctx, job.ID, "me", p); err != nil {
		t.Fatal(err)
	}
	got, _ := store.Job(ctx, job.ID)
	if got.FilesDone != 2 || got.FilesTotal != 5 || got.BytesDone != 20 || got.BytesTotal != 50 || got.Cursor != "a/b.mkv" {
		t.Fatalf("saved = %+v", got)
	}
	// Pause and resume keep the progress (the runner releases on pause).
	if err := store.RequestPause(ctx, job.ID); err != nil {
		t.Fatal(err)
	}
	if err := store.ReleaseLease(ctx, job.ID, "me"); err != nil {
		t.Fatal(err)
	}
	resumed, err := store.BeginMigration(ctx, "Media")
	if err != nil || resumed.ID != job.ID || resumed.State != JobRunning || resumed.Owner != "" || resumed.BytesDone != 20 {
		t.Fatalf("resumed = %+v, %v", resumed, err)
	}
	// A completed job restarts from zero.
	if err := store.AcquireLease(ctx, job.ID, "me", time.Minute); err != nil {
		t.Fatal(err)
	}
	if err := store.SetJobState(ctx, job.ID, "me", JobCompleted, ""); err != nil {
		t.Fatal(err)
	}
	restarted, err := store.BeginMigration(ctx, "Media")
	if err != nil || restarted.FilesDone != 0 || restarted.BytesDone != 0 || restarted.Cursor != "" || restarted.FilesTotal != 5 {
		t.Fatalf("restarted = %+v, %v", restarted, err)
	}
}

// A failed migration resumes with its progress and without its error.
func TestBeginMigrationResumesAFailedJob(t *testing.T) {
	store, _ := testStore(t)
	ctx := context.Background()
	job := beginMigration(t, store, "Media")
	if err := store.AcquireLease(ctx, job.ID, "me", time.Minute); err != nil {
		t.Fatal(err)
	}
	if err := store.SaveMigrationProgress(ctx, job.ID, "me", MigrationProgress{FilesDone: 1, FilesTotal: 3}); err != nil {
		t.Fatal(err)
	}
	if err := store.SetJobState(ctx, job.ID, "me", JobFailed, "disk full"); err != nil {
		t.Fatal(err)
	}
	if failed, _ := store.Job(ctx, job.ID); failed.LastError != "disk full" {
		t.Fatalf("failed = %+v", failed)
	}
	again, err := store.BeginMigration(ctx, "Media")
	if err != nil || again.LastError != "" || again.FilesDone != 1 || again.State != JobRunning {
		t.Fatalf("resumed failure = %+v, %v", again, err)
	}
}

// Migration and rotation exclude each other on one mount; other mounts are
// unaffected.
func TestMigrationAndRotationConflicts(t *testing.T) {
	store, _ := testStore(t)
	ctx := context.Background()
	job := beginMigration(t, store, "Media")
	beginMigration(t, store, "Other")
	if _, err := store.BeginRotation(ctx, "Media"); !errors.Is(err, ErrOtherJobActive) {
		t.Fatalf("rotation over a running migration = %v", err)
	}
	if err := store.RequestPause(ctx, job.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := store.BeginRotation(ctx, "Media"); err != nil {
		t.Fatalf("rotation over a paused migration: %v", err)
	}
	if _, err := store.BeginMigration(ctx, "Media"); !errors.Is(err, ErrOtherJobActive) {
		t.Fatalf("migration over a running rotation = %v", err)
	}
	if err := store.RequestPause(ctx, job.ID); !errors.Is(err, ErrJobState) {
		t.Fatalf("pausing a paused job = %v", err)
	}
	if _, err := store.BeginRotation(ctx, "Other"); !errors.Is(err, ErrOtherJobActive) {
		t.Fatalf("Other still migrates: %v", err)
	}
}

func TestMigrationQueriesFailClosedOnACanceledContext(t *testing.T) {
	store, _ := testStore(t)
	beginMigration(t, store, "Media")
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := store.BeginMigration(ctx, "Media"); err == nil {
		t.Fatal("BeginMigration succeeded on a canceled context")
	}
	if _, err := store.MigrationJob(ctx, "Media"); err == nil {
		t.Fatal("MigrationJob succeeded on a canceled context")
	}
}

func TestBeginMigrationFailsWhenTheJobCannotBeWritten(t *testing.T) {
	store, _ := testStore(t)
	ctx := context.Background()
	if _, _, err := store.Scope(ctx, "Media"); err != nil {
		t.Fatal(err)
	}
	failOn(t, store, "atrest_jobs", "INSERT")
	if _, err := store.BeginMigration(ctx, "Media"); err == nil {
		t.Fatal("BeginMigration succeeded without its job row")
	}
}

// Without a readable job table neither job may start: an unknown state must
// never read as "no conflicting job".
func TestJobsStartFailClosedWhenTheJobTableIsUnreadable(t *testing.T) {
	store, _ := testStore(t)
	ctx := context.Background()
	if _, _, err := store.Scope(ctx, "Media"); err != nil {
		t.Fatal(err)
	}
	if _, err := store.db.ExecContext(ctx, `ALTER TABLE atrest_jobs RENAME TO atrest_jobs_gone`); err != nil {
		t.Fatal(err)
	}
	if _, err := store.BeginMigration(ctx, "Media"); err == nil {
		t.Fatal("BeginMigration succeeded without the job table")
	}
	if _, err := store.BeginRotation(ctx, "Media"); err == nil {
		t.Fatal("BeginRotation succeeded without the job table")
	}
}

// Until the paused holder notices and releases its lease, neither a resume
// nor a rotation may start beside it, and the holder may record no progress.
func TestPausedMigrationStaysExclusiveUntilItsHolderLetsGo(t *testing.T) {
	store, _ := testStore(t)
	ctx := context.Background()
	job := beginMigration(t, store, "Media")
	if err := store.AcquireLease(ctx, job.ID, "old", time.Minute); err != nil {
		t.Fatal(err)
	}
	if err := store.RequestPause(ctx, job.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := store.BeginMigration(ctx, "Media"); !errors.Is(err, ErrJobActive) {
		t.Fatalf("resume beside the holder = %v, want ErrJobActive", err)
	}
	if _, err := store.BeginRotation(ctx, "Media"); !errors.Is(err, ErrOtherJobActive) {
		t.Fatalf("rotation beside the holder = %v, want ErrOtherJobActive", err)
	}
	if err := store.SaveMigrationProgress(ctx, job.ID, "old", MigrationProgress{FilesDone: 9}); !errors.Is(err, ErrLeaseLost) {
		t.Fatalf("progress on a paused job = %v, want ErrLeaseLost", err)
	}
	if err := store.ReleaseLease(ctx, job.ID, "old"); err != nil {
		t.Fatal(err)
	}
	resumed, err := store.BeginMigration(ctx, "Media")
	if err != nil || resumed.State != JobRunning || resumed.FilesDone == 9 {
		t.Fatalf("resume after release = %+v, %v", resumed, err)
	}
}
