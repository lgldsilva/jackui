package vault

import (
	"bytes"
	"context"
	"errors"
	"strings"
	"testing"
)

func TestIdentityCreationFailureLeavesNoRow(t *testing.T) {
	store, _ := testStore(t)
	ctx := context.Background()
	failOn(t, store, "atrest_users", "INSERT")
	if _, err := store.Identity(ctx, 1); err == nil || !strings.Contains(err.Error(), "create identity") {
		t.Fatalf("identity creation under a failing insert: %v", err)
	}
	var n int
	if err := store.db.QueryRowContext(ctx, `SELECT count(*) FROM atrest_users`).Scan(&n); err != nil || n != 0 {
		t.Fatalf("identity rows = %d (err %v), want 0", n, err)
	}
}

func TestScopeCreationFailureLeavesNoScope(t *testing.T) {
	store, _ := testStore(t)
	ctx := context.Background()
	failOn(t, store, "atrest_scopes", "INSERT")
	if _, key, err := store.Scope(ctx, "Media"); err == nil || key != nil || !strings.Contains(err.Error(), "create scope") {
		t.Fatalf("scope creation under a failing insert: key=%v err=%v", key != nil, err)
	}
	if _, err := store.ScopeOf(ctx, "Media"); !errors.Is(err, ErrScopeMissing) {
		t.Fatalf("a failed creation left a scope behind: %v", err)
	}
}

// A mount without a name cannot bind its sealed key to anything; it is refused
// instead of sealing under an empty AAD that every other empty name would share.
func TestScopeRefusesAnEmptyMountName(t *testing.T) {
	store, _ := testStore(t)
	ctx := context.Background()
	if _, key, err := store.Scope(ctx, ""); !errors.Is(err, ErrEnvelope) || key != nil {
		t.Fatalf("empty mount name: key=%v err=%v", key != nil, err)
	}
	if mounts, _ := store.ScopeMounts(ctx); len(mounts) != 0 {
		t.Fatalf("an empty mount name persisted a scope: %v", mounts)
	}
}

func TestGrantRefusesAScopeKeyOfTheWrongSize(t *testing.T) {
	store, scope := shareFixture(t)
	ctx := context.Background()
	if err := store.Grant(ctx, scope, bytes.Repeat([]byte{1}, KeySize-1), 2); !errors.Is(err, ErrEnvelope) {
		t.Fatalf("short scope key: %v", err)
	}
	if ids, _ := store.Recipients(ctx, scope.ID); len(ids) != 0 {
		t.Fatalf("a refused grant stored a wrap for %v", ids)
	}
}

func TestGrantReportsAFailedWrapWrite(t *testing.T) {
	store, scope := shareFixture(t)
	ctx := context.Background()
	failOn(t, store, "atrest_recipients", "INSERT")
	err := store.Grant(ctx, scope, bytes.Repeat([]byte{1}, KeySize), 2)
	if err == nil || !strings.Contains(err.Error(), "vault: grant") {
		t.Fatalf("grant under a failing insert: %v", err)
	}
}
