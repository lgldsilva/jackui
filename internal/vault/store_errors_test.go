package vault

import (
	"bytes"
	"context"
	"errors"
	"testing"

	"github.com/lgldsilva/jackui/internal/dbtest"
)

// Every store call must surface a database failure as an error, never as an
// empty-but-successful answer (a missing scope reads as "plaintext mount").
func TestStoreSurfacesDatabaseErrors(t *testing.T) {
	pool := dbtest.NewIsolatedDB(t)
	mk, err := NewMasterKey(bytes.Repeat([]byte{5}, KeySize))
	if err != nil {
		t.Fatal(err)
	}
	store, err := NewStore(pool, mk)
	if err != nil {
		t.Fatal(err)
	}
	if err := pool.Close(); err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	checks := map[string]error{}
	_, checks["Identity"] = store.Identity(ctx, 1)
	_, _, checks["Scope"] = store.Scope(ctx, "Media")
	checks["Grant"] = store.Grant(ctx, Scope{ID: "s"}, make([]byte, KeySize), 1)
	checks["Revoke"] = store.Revoke(ctx, "s", 1)
	_, checks["Recipients"] = store.Recipients(ctx, "s")
	_, checks["RecipientWrap"] = store.RecipientWrap(ctx, "s", 1)
	_, checks["ScopeMounts"] = store.ScopeMounts(ctx)
	checks["BootCheck"] = store.BootCheck(ctx, []string{"Media"})
	checks["checkScopeOpens"] = store.checkScopeOpens(ctx, "Media")
	for name, err := range checks {
		if err == nil {
			t.Errorf("%s: closed pool reported success", name)
		}
	}
}

func TestNewStoreRefusesNilPool(t *testing.T) {
	if _, err := NewStore(nil, MasterKey{}); err == nil {
		t.Fatal("nil pool accepted")
	}
}

// A stored identity or scope sealed under another master key must not open:
// the store reports the key error instead of minting a replacement.
func TestStoreWrongMasterKeyOnExistingRows(t *testing.T) {
	pool := dbtest.NewIsolatedDB(t)
	ctx := context.Background()
	if _, err := pool.ExecContext(ctx, `INSERT INTO users (id, username, password_hash) VALUES (1, 'alice', 'x')`); err != nil {
		t.Fatal(err)
	}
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
	right, wrong := open(1), open(2)
	if _, err := right.Identity(ctx, 1); err != nil {
		t.Fatal(err)
	}
	sc, key, err := right.Scope(ctx, "Media")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := wrong.Identity(ctx, 1); err == nil {
		t.Fatal("identity opened under the wrong master key")
	}
	if _, _, err := wrong.Scope(ctx, "Media"); err == nil {
		t.Fatal("scope opened under the wrong master key")
	}
	if err := wrong.Grant(ctx, sc, key, 1); err == nil {
		t.Fatal("grant succeeded with an identity that cannot be opened")
	}
	if err := wrong.checkScopeOpens(ctx, "Missing"); err == nil || errors.Is(err, ErrMasterKey) {
		t.Fatalf("a missing scope is a read error, not a key error: %v", err)
	}
}
