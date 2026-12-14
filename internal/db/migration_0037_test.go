package db_test

import (
	"context"
	"os"
	"testing"

	"github.com/lgldsilva/jackui/internal/dbtest"
)

// TestMigration0037RoundTrip: the access policy tables are additive, an invite
// never carries the admin profile, and the down migration refuses to run while
// the policy is active (an older server would ignore restrictions in force).
func TestMigration0037RoundTrip(t *testing.T) {
	pool := dbtest.NewIsolatedDB(t)
	ctx := context.Background()
	run := func(f string) error {
		sqlText, err := os.ReadFile(f)
		if err != nil {
			t.Fatal(err)
		}
		_, err = pool.ExecContext(ctx, string(sqlText))
		return err
	}
	var active bool
	if err := pool.QueryRowContext(ctx, `SELECT active FROM access_policy WHERE id = 1`).Scan(&active); err != nil || active {
		t.Fatalf("0037 must seed an INACTIVE policy: %v %v", active, err)
	}
	if _, err := pool.ExecContext(ctx, `INSERT INTO auth_tokens(token_hash, purpose, expires_at, role) VALUES('h', 'invite', now(), 'admin')`); err == nil {
		t.Fatal("an admin invite must be refused by the schema")
	}
	if _, err := pool.ExecContext(ctx, `INSERT INTO access_audit(operation, result) VALUES('Bad Op', 'ok')`); err == nil {
		t.Fatal("free-text operations must be refused")
	}
	if _, err := pool.ExecContext(ctx, `UPDATE access_policy SET active = true`); err != nil {
		t.Fatal(err)
	}
	if err := run("migrations/0037_access_policy.down.sql"); err == nil {
		t.Fatal("down must refuse while the policy is active")
	}
	if _, err := pool.ExecContext(ctx, `UPDATE access_policy SET active = false`); err != nil {
		t.Fatal(err)
	}
	if err := run("migrations/0037_access_policy.down.sql"); err != nil {
		t.Fatalf("down: %v", err)
	}
	if err := run("migrations/0037_access_policy.down.sql"); err != nil {
		t.Fatalf("down must be idempotent: %v", err)
	}
	if err := run("migrations/0037_access_policy.up.sql"); err != nil {
		t.Fatalf("up again: %v", err)
	}
	if err := run("migrations/0037_access_policy.up.sql"); err != nil {
		t.Fatalf("up must be idempotent: %v", err)
	}
}
