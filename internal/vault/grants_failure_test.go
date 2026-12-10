package vault

import (
	"context"
	"database/sql"
	"errors"
	"strconv"
	"strings"
	"testing"

	"github.com/lgldsilva/jackui/internal/dbtest"
)

// contendedStores returns two stores over ONE private schema: holder (normal
// sessions) and waiter, whose sessions abandon a lock wait after 200 ms. A
// transaction on holder's pool that keeps a lock therefore makes waiter fail
// fast instead of blocking.
func contendedStores(t *testing.T) (holder, waiter *Store, scope Scope) {
	t.Helper()
	pool, dsn := dbtest.NewIsolatedDBDSN(t)
	ctx := context.Background()
	for _, u := range []struct {
		id   int64
		name string
	}{{1, "alice"}, {2, "bob"}} {
		if _, err := pool.ExecContext(ctx,
			`INSERT INTO users (id, username, password_hash) VALUES ($1, $2, 'x')`, u.id, u.name); err != nil {
			t.Fatal(err)
		}
	}
	mk := validMaster(t)
	holder, err := NewStore(pool, mk)
	if err != nil {
		t.Fatal(err)
	}
	quick, err := sql.Open("pgx", dsn+"&lock_timeout=200")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = quick.Close() })
	if waiter, err = NewStore(quick, mk); err != nil {
		t.Fatal(err)
	}
	scope, key, err := holder.Scope(ctx, "Media")
	if err != nil {
		t.Fatal(err)
	}
	clear(key)
	return holder, waiter, scope
}

// holdLock runs stmt in a transaction on s that stays open until the test ends.
func holdLock(t *testing.T, s *Store, stmt string, args ...any) {
	t.Helper()
	tx, err := s.db.BeginTx(context.Background(), nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = tx.Rollback() })
	if _, err := tx.ExecContext(context.Background(), stmt, args...); err != nil {
		t.Fatal(err)
	}
}

func wrapLockKey(scope Scope, user int64) string {
	return "atrest-wrap:" + scope.ID + ":" + strconv.FormatInt(user, 10)
}

const advisoryLock = `SELECT pg_advisory_xact_lock(hashtextextended($1, 0))`

func TestGrantShareFailsWhileTheRecipientWrapIsLocked(t *testing.T) {
	holder, waiter, scope := contendedStores(t)
	ctx := context.Background()
	holdLock(t, holder, advisoryLock, wrapLockKey(scope, 2))
	_, err := waiter.GrantShare(ctx, newShare(scope, 2, item(1), true))
	if err == nil || !strings.Contains(err.Error(), "lock recipient wrap") {
		t.Fatalf("grant under a held wrap lock: %v", err)
	}
	assertCount(t, "shares left by a failed grant", len(mustShares(holder.SharesForRecipient(ctx, 2))), 0)
	if ids, _ := holder.Recipients(ctx, scope.ID); len(ids) != 0 {
		t.Fatalf("a failed grant left wraps for %v", ids)
	}
}

func TestGrantShareFailsWhileTheScopeRowIsLocked(t *testing.T) {
	holder, waiter, scope := contendedStores(t)
	ctx := context.Background()
	holdLock(t, holder, `SELECT 1 FROM atrest_scopes WHERE mount_name = 'Media' FOR UPDATE`)
	_, err := waiter.GrantShare(ctx, newShare(scope, 2, item(1), true))
	if err == nil || errors.Is(err, ErrScopeMissing) {
		t.Fatalf("a lock timeout must not read as a missing scope: %v", err)
	}
	assertCount(t, "shares left by a failed grant", len(mustShares(holder.SharesForRecipient(ctx, 2))), 0)
}

func TestRevokeShareFailsWhileTheRecipientWrapIsLocked(t *testing.T) {
	holder, waiter, scope := contendedStores(t)
	ctx := context.Background()
	rec, err := holder.GrantShare(ctx, newShare(scope, 2, item(1), true))
	if err != nil {
		t.Fatal(err)
	}
	holdLock(t, holder, advisoryLock, wrapLockKey(scope, 2))
	if _, err := waiter.RevokeShare(ctx, rec.ID); err == nil || !strings.Contains(err.Error(), "lock recipient wrap") {
		t.Fatalf("revoke under a held wrap lock: %v", err)
	}
	if got, _ := holder.Share(ctx, rec.ID); got.Revoked {
		t.Fatal("a failed revoke marked the share revoked")
	}
	if _, err := holder.RecipientWrap(ctx, scope.ID, 2); err != nil {
		t.Fatalf("a failed revoke dropped the wrap: %v", err)
	}
}

// A commit that PostgreSQL refuses (here: a deferred constraint raising at
// COMMIT) must leave neither the share nor the wrap behind.
func TestGrantShareReportsAFailedCommit(t *testing.T) {
	store, scope := shareFixture(t)
	ctx := context.Background()
	for _, stmt := range []string{
		`CREATE FUNCTION vault_test_commit_fail() RETURNS trigger AS $$
		 BEGIN RAISE EXCEPTION 'injected commit failure'; END $$ LANGUAGE plpgsql`,
		`CREATE CONSTRAINT TRIGGER vault_test_commit_fail AFTER INSERT ON atrest_recipients
		 DEFERRABLE INITIALLY DEFERRED FOR EACH ROW EXECUTE FUNCTION vault_test_commit_fail()`,
	} {
		if _, err := store.db.ExecContext(ctx, stmt); err != nil {
			t.Fatal(err)
		}
	}
	_, err := store.GrantShare(ctx, newShare(scope, 2, item(1), true))
	if err == nil || !strings.Contains(err.Error(), "vault: commit") {
		t.Fatalf("grant with a failing commit: %v", err)
	}
	assertCount(t, "shares after a failed commit", len(mustShares(store.SharesForRecipient(ctx, 2))), 0)
	if ids, _ := store.Recipients(ctx, scope.ID); len(ids) != 0 {
		t.Fatalf("a failed commit left wraps for %v", ids)
	}
}

func TestGrantShareRefusesAScopeKeyThatDoesNotOpen(t *testing.T) {
	store, scope := shareFixture(t)
	ctx := context.Background()
	if _, err := store.db.ExecContext(ctx,
		`UPDATE atrest_scopes SET key_sealed = '\x00' WHERE mount_name = 'Media'`); err != nil {
		t.Fatal(err)
	}
	if _, err := store.GrantShare(ctx, newShare(scope, 2, item(1), true)); !errors.Is(err, ErrEnvelope) {
		t.Fatalf("grant over a damaged scope key: %v", err)
	}
	assertCount(t, "shares", len(mustShares(store.SharesForRecipient(ctx, 2))), 0)
}
