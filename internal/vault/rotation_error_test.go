package vault

import (
	"bytes"
	"context"
	"errors"
	"testing"

	"github.com/lgldsilva/jackui/internal/dbtest"
)

func TestRotationKeysSurfacesADatabaseError(t *testing.T) {
	pool := dbtest.NewIsolatedDB(t)
	store, err := NewStore(pool, validMaster(t))
	if err != nil {
		t.Fatal(err)
	}
	if err := pool.Close(); err != nil {
		t.Fatal(err)
	}
	_, _, err = store.RotationKeys(context.Background(), "Media")
	if err == nil || errors.Is(err, ErrScopeMissing) || errors.Is(err, ErrNoRotation) {
		t.Fatalf("a database failure must not read as a missing or idle rotation: %v", err)
	}
}

// A scope row whose name cannot seal a key (empty) is refused before any job
// exists, so the mount is not left half-rotating.
func TestBeginRotationRefusesAScopeThatCannotSealTheNextKey(t *testing.T) {
	store, _ := shareFixture(t)
	ctx := context.Background()
	if _, err := store.db.ExecContext(ctx,
		`INSERT INTO atrest_scopes (id, mount_name, key_sealed) VALUES ('nameless', '', '\x00')`); err != nil {
		t.Fatal(err)
	}
	if _, err := store.BeginRotation(ctx, ""); !errors.Is(err, ErrEnvelope) {
		t.Fatalf("rotation of a nameless scope: %v", err)
	}
	if jobs, _ := store.Jobs(ctx, JobRotation); len(jobs) != 0 {
		t.Fatalf("a refused rotation left jobs: %+v", jobs)
	}
}

func TestBeginRotationSurfacesAnUnreadableJobTable(t *testing.T) {
	store, _ := shareFixture(t)
	ctx := context.Background()
	if _, err := store.db.ExecContext(ctx, `DROP TABLE atrest_jobs CASCADE`); err != nil {
		t.Fatal(err)
	}
	if _, err := store.BeginRotation(ctx, "Media"); err == nil {
		t.Fatal("rotation began without being able to read the job table")
	}
	if _, _, err := store.RotationKeys(ctx, "Media"); !errors.Is(err, ErrNoRotation) {
		t.Fatalf("a failed begin left a next key behind: %v", err)
	}
}

func TestCompleteRotationRefusesAMountWithoutANextKey(t *testing.T) {
	store, _ := shareFixture(t)
	ctx := context.Background()
	job := beganRotation(t, store)
	if _, err := store.db.ExecContext(ctx, `UPDATE atrest_scopes SET key_sealed_next = NULL`); err != nil {
		t.Fatal(err)
	}
	if err := store.CompleteRotation(ctx, job.ID, "a"); !errors.Is(err, ErrNoRotation) {
		t.Fatalf("completion without a next key: %v", err)
	}
	if j, _ := store.Job(ctx, job.ID); j.State != JobRunning {
		t.Fatalf("job after a refused completion = %+v", j)
	}
}

func TestCompleteRotationRefusesACorruptNextKey(t *testing.T) {
	store, _ := shareFixture(t)
	ctx := context.Background()
	job := beganRotation(t, store)
	_, before, _ := store.Scope(ctx, "Media")
	if _, err := store.db.ExecContext(ctx, `UPDATE atrest_scopes SET key_sealed_next = '\x00'`); err != nil {
		t.Fatal(err)
	}
	if err := store.CompleteRotation(ctx, job.ID, "a"); !errors.Is(err, ErrEnvelope) {
		t.Fatalf("completion with a corrupt next key: %v", err)
	}
	if _, cur, _ := store.Scope(ctx, "Media"); !bytes.Equal(cur, before) {
		t.Fatal("a refused completion swapped the key")
	}
}

func TestCompleteRotationRollsBackWhenTheJobRowCannotBeUpdated(t *testing.T) {
	store, scope := shareFixture(t)
	ctx := context.Background()
	if _, err := store.GrantShare(ctx, newShare(scope, 2, item(1), true)); err != nil {
		t.Fatal(err)
	}
	_, before, _ := store.Scope(ctx, "Media")
	wrapBefore, _ := store.RecipientWrap(ctx, scope.ID, 2)
	job := beganRotation(t, store)
	failOn(t, store, "atrest_jobs", "UPDATE")
	if err := store.CompleteRotation(ctx, job.ID, "a"); err == nil {
		t.Fatal("completion succeeded without marking its job")
	}
	if _, cur, _ := store.Scope(ctx, "Media"); !bytes.Equal(cur, before) {
		t.Fatal("a failed completion swapped the key")
	}
	if wrapAfter, _ := store.RecipientWrap(ctx, scope.ID, 2); !bytes.Equal(wrapAfter, wrapBefore) {
		t.Fatal("a failed completion rewrapped a recipient")
	}
}

func TestCompleteRotationRollsBackWhenRecipientsCannotBeRead(t *testing.T) {
	store, _ := shareFixture(t)
	ctx := context.Background()
	job := beganRotation(t, store)
	_, before, _ := store.Scope(ctx, "Media")
	if _, err := store.db.ExecContext(ctx, `ALTER TABLE atrest_users DROP COLUMN public_key CASCADE`); err != nil {
		t.Fatal(err)
	}
	if err := store.CompleteRotation(ctx, job.ID, "a"); err == nil {
		t.Fatal("completion succeeded without reading its recipients")
	}
	if _, cur, _ := store.Scope(ctx, "Media"); !bytes.Equal(cur, before) {
		t.Fatal("a failed completion swapped the key")
	}
}

func TestCompleteRotationFailsWhenTheScopeCannotBeLocked(t *testing.T) {
	store, _ := shareFixture(t)
	ctx := context.Background()
	job := beganRotation(t, store)
	if _, err := store.db.ExecContext(ctx, `ALTER TABLE atrest_scopes DROP COLUMN key_sealed_next`); err != nil {
		t.Fatal(err)
	}
	if err := store.CompleteRotation(ctx, job.ID, "a"); err == nil || errors.Is(err, ErrScopeMissing) {
		t.Fatalf("completion with an unreadable scope row: %v", err)
	}
	if j, _ := store.Job(ctx, job.ID); j.State != JobRunning {
		t.Fatalf("job after a failed completion = %+v", j)
	}
}
