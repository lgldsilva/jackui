package vault

import (
	"bytes"
	"context"
	"errors"
	"testing"
	"time"
)

// beganRotation starts a rotation and takes its lease as owner "a".
func beganRotation(t *testing.T, store *Store) Job {
	t.Helper()
	ctx := context.Background()
	job, err := store.BeginRotation(ctx, "Media")
	if err != nil {
		t.Fatal(err)
	}
	if err := store.AcquireLease(ctx, job.ID, "a", time.Minute); err != nil {
		t.Fatal(err)
	}
	return job
}

func TestCompleteRotationRollsBackWhenARewrapFails(t *testing.T) {
	store, scope := shareFixture(t)
	ctx := context.Background()
	if _, err := store.GrantShare(ctx, newShare(scope, 2, item(1), true)); err != nil {
		t.Fatal(err)
	}
	_, before, _ := store.Scope(ctx, "Media")
	job := beganRotation(t, store)
	failOn(t, store, "atrest_recipients", "UPDATE")
	if err := store.CompleteRotation(ctx, job.ID, "a"); err == nil {
		t.Fatal("completion succeeded without rewrapping the recipient")
	}
	if _, cur, _ := store.Scope(ctx, "Media"); !bytes.Equal(cur, before) {
		t.Fatal("a failed completion swapped the key")
	}
	if j, _ := store.Job(ctx, job.ID); j.State != JobRunning {
		t.Fatalf("job after a failed completion = %+v", j)
	}
}

func TestCompleteRotationRollsBackWhenTheKeySwapFails(t *testing.T) {
	store, _ := shareFixture(t)
	ctx := context.Background()
	job := beganRotation(t, store)
	failOn(t, store, "atrest_scopes", "UPDATE")
	if err := store.CompleteRotation(ctx, job.ID, "a"); err == nil {
		t.Fatal("completion succeeded without swapping the key")
	}
	if _, _, err := store.RotationKeys(ctx, "Media"); err != nil {
		t.Fatalf("the next key must survive a failed completion: %v", err)
	}
}

func TestBeginRotationFailsWhenTheJobCannotBeWritten(t *testing.T) {
	store, _ := shareFixture(t)
	ctx := context.Background()
	failOn(t, store, "atrest_jobs", "INSERT")
	if _, err := store.BeginRotation(ctx, "Media"); err == nil {
		t.Fatal("rotation began without its job row")
	}
	if _, _, err := store.RotationKeys(ctx, "Media"); !errors.Is(err, ErrNoRotation) {
		t.Fatalf("a failed begin left a next key behind: %v", err)
	}
}

func TestBeginRotationFailsWhenTheNextKeyCannotBeStored(t *testing.T) {
	store, _ := shareFixture(t)
	failOn(t, store, "atrest_scopes", "UPDATE")
	if _, err := store.BeginRotation(context.Background(), "Media"); err == nil {
		t.Fatal("rotation began without storing the next key")
	}
}

// A grant that commits after a completed rotation wraps the NEW key: the wrap
// is computed under the scope row lock, never from a key read before it.
func TestGrantAfterRotationWrapsTheCurrentKey(t *testing.T) {
	store, scope := shareFixture(t)
	ctx := context.Background()
	job := beganRotation(t, store)
	_, next, err := store.RotationKeys(ctx, "Media")
	if err != nil {
		t.Fatal(err)
	}
	if err := store.CompleteRotation(ctx, job.ID, "a"); err != nil {
		t.Fatal(err)
	}
	if _, err := store.GrantShare(ctx, newShare(scope, 3, item(4), false)); err != nil {
		t.Fatal(err)
	}
	carol, _ := store.Identity(ctx, 3)
	wrapped, _ := store.RecipientWrap(ctx, scope.ID, 3)
	if got, err := carol.UnwrapScopeKey(wrapped); err != nil || !bytes.Equal(got, next) {
		t.Fatalf("grant wrapped a stale key: %v", err)
	}
}

func TestGrantRefusesAScopeOfAnotherMount(t *testing.T) {
	store, scope := shareFixture(t)
	ctx := context.Background()
	other, key, err := store.Scope(ctx, "Other")
	if err != nil {
		t.Fatal(err)
	}
	clear(key)
	bad := newShare(Scope{ID: other.ID, MountName: scope.MountName}, 2, item(5), false)
	if _, err := store.GrantShare(ctx, bad); !errors.Is(err, ErrShareInvalid) {
		t.Fatalf("mismatched scope: err = %v", err)
	}
	gone := newShare(Scope{ID: scope.ID, MountName: "Gone"}, 2, item(5), false)
	if _, err := store.GrantShare(ctx, gone); !errors.Is(err, ErrScopeMissing) {
		t.Fatalf("unknown mount: err = %v", err)
	}
}

func TestCompleteRotationRefusesACorruptRecipientKey(t *testing.T) {
	store, scope := shareFixture(t)
	ctx := context.Background()
	if _, err := store.GrantShare(ctx, newShare(scope, 2, item(1), false)); err != nil {
		t.Fatal(err)
	}
	job := beganRotation(t, store)
	if _, err := store.db.ExecContext(ctx, `UPDATE atrest_users SET public_key = '\x0102' WHERE user_id = 2`); err != nil {
		t.Fatal(err)
	}
	if err := store.CompleteRotation(ctx, job.ID, "a"); err == nil {
		t.Fatal("completion rewrapped for a corrupt public key")
	}
	if _, _, err := store.RotationKeys(ctx, "Media"); err != nil {
		t.Fatalf("a refused completion lost the next key: %v", err)
	}
}

func TestRotationKeysRefusesACorruptNextKey(t *testing.T) {
	store, _ := shareFixture(t)
	ctx := context.Background()
	beganRotation(t, store)
	if _, err := store.db.ExecContext(ctx, `UPDATE atrest_scopes SET key_sealed_next = '\x00' WHERE mount_name = 'Media'`); err != nil {
		t.Fatal(err)
	}
	if _, _, err := store.RotationKeys(ctx, "Media"); err == nil {
		t.Fatal("a corrupt next key opened")
	}
	if _, err := store.db.ExecContext(ctx, `UPDATE atrest_scopes SET key_sealed = '\x00' WHERE mount_name = 'Media'`); err != nil {
		t.Fatal(err)
	}
	if _, _, err := store.RotationKeys(ctx, "Media"); err == nil {
		t.Fatal("a corrupt current key opened")
	}
}
