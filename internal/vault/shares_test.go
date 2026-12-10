package vault

import (
	"context"
	"errors"
	"testing"
)

// shareFixture is a store with users alice(1), bob(2), carol(3) and the scope
// of mount "Media".
func shareFixture(t *testing.T) (*Store, Scope) {
	t.Helper()
	store, _ := testStore(t)
	ctx := context.Background()
	if _, err := store.db.ExecContext(ctx,
		`INSERT INTO users (id, username, password_hash) VALUES (3, 'carol', 'x')`); err != nil {
		t.Fatal(err)
	}
	scope, key, err := store.Scope(ctx, "Media")
	if err != nil {
		t.Fatal(err)
	}
	clear(key)
	return store, scope
}

func item(b byte) [16]byte {
	var id [16]byte
	for i := range id {
		id[i] = b
	}
	return id
}

func newShare(scope Scope, recipient int64, id [16]byte, canWrite bool) NewShare {
	return NewShare{Scope: scope, OwnerUserID: 1, ItemKind: ItemDir, ItemID: id,
		MountPath: "Movies", RecipientUserID: recipient, CanWrite: canWrite}
}

func TestGrantShareValidation(t *testing.T) {
	store, scope := shareFixture(t)
	ctx := context.Background()
	other := Scope{ID: "nope", MountName: "Media"}
	cases := []struct {
		name string
		in   NewShare
	}{
		{"bad kind", func() NewShare { s := newShare(scope, 2, item(1), true); s.ItemKind = "link"; return s }()},
		{"empty item", newShare(scope, 2, [16]byte{}, true)},
		{"empty scope", newShare(Scope{MountName: "Media"}, 2, item(1), true)},
		{"self share", newShare(scope, 1, item(1), true)},
		{"missing recipient", newShare(scope, 0, item(1), true)},
		{"scope of another mount", newShare(other, 2, item(1), true)},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if _, err := store.GrantShare(ctx, tc.in); !errors.Is(err, ErrShareInvalid) {
				t.Fatalf("err = %v, want ErrShareInvalid", err)
			}
		})
	}
}

func TestGrantShareWrapsAndListings(t *testing.T) {
	store, scope := shareFixture(t)
	ctx := context.Background()
	rec, err := store.GrantShare(ctx, newShare(scope, 2, item(1), false))
	if err != nil {
		t.Fatal(err)
	}
	if rec.OwnerUsername != "alice" || rec.RecipientUsername != "bob" || rec.MountName != "Media" ||
		rec.CanWrite || rec.Revoked || rec.ItemID != item(1) || rec.CreatedAt.IsZero() {
		t.Fatalf("unexpected record %+v", rec)
	}
	// The wrap opens with the recipient's identity to the scope key.
	wrapped, err := store.RecipientWrap(ctx, scope.ID, 2)
	if err != nil {
		t.Fatal(err)
	}
	bob, err := store.Identity(ctx, 2)
	if err != nil {
		t.Fatal(err)
	}
	_, key, err := store.Scope(ctx, "Media")
	if err != nil {
		t.Fatal(err)
	}
	got, err := bob.UnwrapScopeKey(wrapped)
	if err != nil || string(got) != string(key) {
		t.Fatalf("wrap does not open to the scope key: %v", err)
	}
	if _, err := store.GrantShare(ctx, newShare(scope, 3, item(2), true)); err != nil {
		t.Fatal(err)
	}
	assertCount(t, "on item 1", len(mustShares(store.SharesOnItem(ctx, scope.ID, item(1)))), 1)
	assertCount(t, "bob's shares", len(mustShares(store.SharesForRecipient(ctx, 2))), 1)
	assertCount(t, "carol in scope", len(mustShares(store.ActiveShares(ctx, scope.ID, 3))), 1)
	assertCount(t, "alice in scope", len(mustShares(store.ActiveShares(ctx, scope.ID, 1))), 0)

	access := rec.Access()
	if access.OwnerUser != "alice" || access.RecipientUser != "bob" || access.CanWrite || access.ItemID != item(1) {
		t.Fatalf("Access() = %+v", access)
	}
}

func TestRegrantReactivatesOneRow(t *testing.T) {
	store, scope := shareFixture(t)
	ctx := context.Background()
	first, err := store.GrantShare(ctx, newShare(scope, 2, item(1), false))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := store.RevokeShare(ctx, first.ID); err != nil {
		t.Fatal(err)
	}
	again, err := store.GrantShare(ctx, newShare(scope, 2, item(1), true))
	if err != nil {
		t.Fatal(err)
	}
	if again.ID != first.ID || again.Revoked || !again.CanWrite {
		t.Fatalf("re-grant = %+v, want the same row re-activated with write", again)
	}
}

func TestRevokeDropsWrapOnlyWhenUnused(t *testing.T) {
	store, scope := shareFixture(t)
	ctx := context.Background()
	a, err := store.GrantShare(ctx, newShare(scope, 2, item(1), true))
	if err != nil {
		t.Fatal(err)
	}
	b, err := store.GrantShare(ctx, newShare(scope, 2, item(2), true))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := store.RevokeShare(ctx, a.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := store.RecipientWrap(ctx, scope.ID, 2); err != nil {
		t.Fatalf("wrap dropped while another share needs it: %v", err)
	}
	rec, err := store.RevokeShare(ctx, b.ID)
	if err != nil || !rec.Revoked {
		t.Fatalf("revoke = %+v, %v", rec, err)
	}
	if _, err := store.RecipientWrap(ctx, scope.ID, 2); err == nil {
		t.Fatal("wrap kept after the last share was revoked")
	}
	// Idempotent and not listed any more.
	if rec, err := store.RevokeShare(ctx, b.ID); err != nil || !rec.Revoked {
		t.Fatalf("second revoke = %+v, %v", rec, err)
	}
	assertCount(t, "bob's shares", len(mustShares(store.SharesForRecipient(ctx, 2))), 0)
	if _, err := store.RevokeShare(ctx, "missing"); !errors.Is(err, ErrShareNotFound) {
		t.Fatalf("unknown id: err = %v", err)
	}
	if _, err := store.Share(ctx, "missing"); !errors.Is(err, ErrShareNotFound) {
		t.Fatalf("unknown id: err = %v", err)
	}
}

func TestShareStoreClosedPool(t *testing.T) {
	store, scope := shareFixture(t)
	ctx := context.Background()
	rec, err := store.GrantShare(ctx, newShare(scope, 2, item(1), true))
	if err != nil {
		t.Fatal(err)
	}
	_ = store.db.Close()
	if _, err := store.GrantShare(ctx, newShare(scope, 3, item(2), true)); err == nil {
		t.Fatal("grant on a closed pool succeeded")
	}
	if _, err := store.RevokeShare(ctx, rec.ID); err == nil {
		t.Fatal("revoke on a closed pool succeeded")
	}
	if _, err := store.SharesForRecipient(ctx, 2); err == nil {
		t.Fatal("list on a closed pool succeeded")
	}
	if err := store.Audit(ctx, AuditEvent{Action: AuditShareGrant}); err == nil {
		t.Fatal("audit on a closed pool succeeded")
	}
	if _, err := store.AuditTrail(ctx, "", 10); err == nil {
		t.Fatal("audit trail on a closed pool succeeded")
	}
}

func TestAuditTrail(t *testing.T) {
	store, _ := shareFixture(t)
	ctx := context.Background()
	events := []AuditEvent{
		{Action: AuditShareGrant, ActorUserID: 1, MountName: "Media", SubjectID: "s1", TargetUserID: 2},
		{Action: AuditRotationStart, MountName: "Other", SubjectID: "j1"},
		{Action: AuditAdminRead, ActorUserID: 1, MountName: "Media", TargetUserID: 3, Detail: "list"},
	}
	for _, ev := range events {
		if err := store.Audit(ctx, ev); err != nil {
			t.Fatal(err)
		}
	}
	all, err := store.AuditTrail(ctx, "", 0)
	if err != nil {
		t.Fatal(err)
	}
	if len(all) != 1 || all[0].Action != AuditAdminRead {
		t.Fatalf("limit clamp to 1: got %+v", all)
	}
	media, err := store.AuditTrail(ctx, "Media", 1000)
	if err != nil {
		t.Fatal(err)
	}
	if len(media) != 2 || media[1].Action != AuditShareGrant || media[1].TargetUserID != 2 || media[1].ActorUserID != 1 {
		t.Fatalf("media trail = %+v", media)
	}
	other, err := store.AuditTrail(ctx, "Other", 10)
	if err != nil || len(other) != 1 || other[0].ActorUserID != 0 {
		t.Fatalf("system event = %+v, %v", other, err)
	}
}

func mustShares(recs []ShareRecord, err error) []ShareRecord {
	if err != nil {
		panic(err)
	}
	return recs
}

func assertCount(t *testing.T, what string, got, want int) {
	t.Helper()
	if got != want {
		t.Fatalf("%s: %d, want %d", what, got, want)
	}
}

// failOn installs a trigger that makes every op on table raise, to drive the
// rollback paths without a fake driver.
func failOn(t *testing.T, store *Store, table, op string) {
	t.Helper()
	ctx := context.Background()
	stmts := []string{
		`CREATE OR REPLACE FUNCTION vault_test_fail() RETURNS trigger AS $$
		 BEGIN RAISE EXCEPTION 'injected failure'; END $$ LANGUAGE plpgsql`,
		`CREATE TRIGGER vault_test_fail_` + table + ` BEFORE ` + op + ` ON ` + table +
			` FOR EACH ROW EXECUTE FUNCTION vault_test_fail()`,
	}
	for _, s := range stmts {
		if _, err := store.db.ExecContext(ctx, s); err != nil {
			t.Fatal(err)
		}
	}
}

func TestGrantRollsBackWhenTheWrapFails(t *testing.T) {
	store, scope := shareFixture(t)
	ctx := context.Background()
	failOn(t, store, "atrest_recipients", "INSERT")
	if _, err := store.GrantShare(ctx, newShare(scope, 2, item(1), true)); err == nil {
		t.Fatal("grant succeeded without its wrap")
	}
	assertCount(t, "shares after rollback", len(mustShares(store.SharesForRecipient(ctx, 2))), 0)
}

func TestGrantFailsWhenTheShareInsertFails(t *testing.T) {
	store, scope := shareFixture(t)
	failOn(t, store, "atrest_shares", "INSERT")
	if _, err := store.GrantShare(context.Background(), newShare(scope, 2, item(1), true)); err == nil {
		t.Fatal("grant succeeded")
	}
}

func TestRevokeRollsBackWhenTheWrapDropFails(t *testing.T) {
	store, scope := shareFixture(t)
	ctx := context.Background()
	rec, err := store.GrantShare(ctx, newShare(scope, 2, item(1), true))
	if err != nil {
		t.Fatal(err)
	}
	failOn(t, store, "atrest_recipients", "DELETE")
	if _, err := store.RevokeShare(ctx, rec.ID); err == nil {
		t.Fatal("revoke succeeded")
	}
	again, err := store.Share(ctx, rec.ID)
	if err != nil || again.Revoked {
		t.Fatalf("revocation leaked out of the failed transaction: %+v, %v", again, err)
	}
}

func TestRevokeFailsWhenTheUpdateFails(t *testing.T) {
	store, scope := shareFixture(t)
	ctx := context.Background()
	rec, err := store.GrantShare(ctx, newShare(scope, 2, item(1), true))
	if err != nil {
		t.Fatal(err)
	}
	failOn(t, store, "atrest_shares", "UPDATE")
	if _, err := store.RevokeShare(ctx, rec.ID); err == nil {
		t.Fatal("revoke succeeded")
	}
}

func TestScanShareRejectsBadIdentity(t *testing.T) {
	store, scope := shareFixture(t)
	ctx := context.Background()
	rec, err := store.GrantShare(ctx, newShare(scope, 2, item(1), true))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := store.db.ExecContext(ctx, `UPDATE atrest_shares SET item_id = '\x01' WHERE id = $1`, rec.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := store.Share(ctx, rec.ID); err == nil {
		t.Fatal("short identity accepted")
	}
}

func TestScopeOf(t *testing.T) {
	store, scope := shareFixture(t)
	ctx := context.Background()
	got, err := store.ScopeOf(ctx, "Media")
	if err != nil || got != scope {
		t.Fatalf("ScopeOf = %+v, %v", got, err)
	}
	if _, err := store.ScopeOf(ctx, "Nope"); !errors.Is(err, ErrScopeMissing) {
		t.Fatalf("missing scope: err = %v", err)
	}
}
