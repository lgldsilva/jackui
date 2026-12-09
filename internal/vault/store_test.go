package vault

import (
	"bytes"
	"context"
	"database/sql"
	"errors"
	"strings"
	"testing"

	"github.com/lgldsilva/jackui/internal/dbtest"
)

// testStore builds a store on an isolated schema with two users.
func testStore(t *testing.T) (*Store, MasterKey) {
	t.Helper()
	pool := dbtest.NewIsolatedDB(t)
	ctx := context.Background()
	for _, u := range []struct {
		id   int64
		name string
	}{{1, "alice"}, {2, "bob"}} {
		if _, err := pool.ExecContext(ctx,
			`INSERT INTO users (id, username, password_hash) VALUES ($1, $2, 'x')`, u.id, u.name); err != nil {
			t.Fatalf("insert user: %v", err)
		}
	}
	mk, err := NewMasterKey(bytes.Repeat([]byte{3}, KeySize))
	if err != nil {
		t.Fatal(err)
	}
	store, err := NewStore(pool, mk)
	if err != nil {
		t.Fatal(err)
	}
	return store, mk
}

func TestStoreIdentityIdempotent(t *testing.T) {
	store, mk := testStore(t)
	ctx := context.Background()
	first, err := store.Identity(ctx, 1)
	if err != nil {
		t.Fatalf("Identity: %v", err)
	}
	second, err := store.Identity(ctx, 1)
	if err != nil {
		t.Fatalf("Identity again: %v", err)
	}
	if first.Public != second.Public || first.Private != second.Private {
		t.Fatal("identity changed between calls")
	}
	// The stored row opens with the same master key and belongs to the user.
	stored, err := store.mk.OpenIdentity(1, first.Public[:], mustSeal(t, mk, 1, first))
	if err != nil {
		t.Fatalf("reopen identity: %v", err)
	}
	if stored.Public != first.Public {
		t.Fatal("reopened identity differs")
	}
	other, err := store.Identity(ctx, 2)
	if err != nil {
		t.Fatal(err)
	}
	if other.Public == first.Public {
		t.Fatal("users share an identity")
	}
}

func mustSeal(t *testing.T, mk MasterKey, userID int64, id *Identity) []byte {
	t.Helper()
	sealed, err := mk.SealIdentity(userID, id)
	if err != nil {
		t.Fatal(err)
	}
	return sealed
}

func TestStoreScopeAndGrants(t *testing.T) {
	store, _ := testStore(t)
	ctx := context.Background()
	scope, key, err := store.Scope(ctx, "Media")
	if err != nil {
		t.Fatalf("Scope: %v", err)
	}
	if scope.ID == "" || scope.MountName != "Media" || len(key) != KeySize {
		t.Fatalf("scope = %+v, key len %d", scope, len(key))
	}
	again, key2, err := store.Scope(ctx, "Media")
	if err != nil {
		t.Fatal(err)
	}
	if again.ID != scope.ID || !bytes.Equal(key, key2) {
		t.Fatal("scope is not stable")
	}
	if _, _, err := store.Scope(ctx, "Other"); err != nil {
		t.Fatal(err)
	}
	if err := store.Grant(ctx, scope, key, 1); err != nil {
		t.Fatalf("Grant: %v", err)
	}
	ids, err := store.Recipients(ctx, scope.ID)
	if err != nil {
		t.Fatal(err)
	}
	if len(ids) != 1 || ids[0] != 1 {
		t.Fatalf("recipients = %v", ids)
	}
	wrapped, err := store.RecipientWrap(ctx, scope.ID, 1)
	if err != nil {
		t.Fatal(err)
	}
	id, err := store.Identity(ctx, 1)
	if err != nil {
		t.Fatal(err)
	}
	got, err := id.UnwrapScopeKey(wrapped)
	if err != nil {
		t.Fatalf("unwrap: %v", err)
	}
	if !bytes.Equal(got, key) {
		t.Fatal("granted wrap does not open the scope key")
	}
	// A user without a grant cannot open it.
	bob, err := store.Identity(ctx, 2)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := bob.UnwrapScopeKey(wrapped); err == nil {
		t.Fatal("wrap opened for the wrong user")
	}
	if err := store.Revoke(ctx, scope.ID, 1); err != nil {
		t.Fatalf("Revoke: %v", err)
	}
	if ids, _ := store.Recipients(ctx, scope.ID); len(ids) != 0 {
		t.Fatalf("recipients after revoke = %v", ids)
	}
	if _, err := store.RecipientWrap(ctx, scope.ID, 1); !errors.Is(err, sql.ErrNoRows) {
		t.Fatalf("wrap after revoke: %v, want sql.ErrNoRows", err)
	}
}

func TestStoreBootCheck(t *testing.T) {
	store, _ := testStore(t)
	ctx := context.Background()
	for _, name := range []string{"Media", "Archive"} {
		if _, _, err := store.Scope(ctx, name); err != nil {
			t.Fatal(err)
		}
	}
	if err := store.BootCheck(ctx, []string{"Media", "Archive"}); err != nil {
		t.Fatalf("BootCheck: %v", err)
	}
	names, err := store.ScopeMounts(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if len(names) != 2 {
		t.Fatalf("scopes = %v", names)
	}
	// Dropping a mount from the encrypted list must fail closed.
	if err := store.BootCheck(ctx, []string{"Media"}); !errors.Is(err, ErrScopeOrphan) {
		t.Fatalf("orphan scope: %v, want ErrScopeOrphan", err)
	}
	// An empty list is refused while scopes exist.
	if err := store.BootCheck(ctx, nil); !errors.Is(err, ErrScopeOrphan) {
		t.Fatalf("all scopes orphaned: %v", err)
	}
}

// T022: a master key that cannot open the stored scopes must fail boot with an
// operator-facing error, not surface later as a failure on every read.
func TestStoreBootCheckRefusesWrongMasterKey(t *testing.T) {
	pool := dbtest.NewIsolatedDB(t)
	ctx := context.Background()
	open := func(b byte) *Store {
		mk, err := NewMasterKey(bytes.Repeat([]byte{b}, KeySize))
		if err != nil {
			t.Fatal(err)
		}
		st, err := NewStore(pool, mk)
		if err != nil {
			t.Fatal(err)
		}
		return st
	}
	right, wrong := open(3), open(9)
	if _, _, err := right.Scope(ctx, "Media"); err != nil {
		t.Fatal(err)
	}
	err := wrong.BootCheck(ctx, []string{"Media"})
	if !errors.Is(err, ErrMasterKey) || !strings.Contains(err.Error(), `"Media"`) {
		t.Fatalf("wrong master key: %v, want ErrMasterKey naming the mount", err)
	}
	if err := right.BootCheck(ctx, []string{"Media"}); err != nil {
		t.Fatalf("right key must still boot: %v", err)
	}
}
