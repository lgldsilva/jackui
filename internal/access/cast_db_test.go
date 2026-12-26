package access

import (
	"testing"

	"github.com/lgldsilva/jackui/internal/auth"
)

func TestCastAllowed(t *testing.T) {
	f := newFixture(t)
	exec := func(q string, args ...any) {
		t.Helper()
		if _, err := f.svc.DB.ExecContext(t.Context(), q, args...); err != nil {
			t.Fatal(err)
		}
		f.svc.Invalidate()
	}
	var id int
	if err := f.svc.DB.QueryRowContext(t.Context(), `INSERT INTO users (username, password_hash, role, status) VALUES ('tv-user','x','user','active') RETURNING id`).Scan(&id); err != nil {
		t.Fatal(err)
	}
	c := claims(id, auth.RoleUser, false)
	want := func(step string, role auth.Role, ok bool) {
		t.Helper()
		if gotRole, got, err := f.svc.CastAllowed(t.Context(), c, heldHash); err != nil || got != ok || gotRole != role {
			t.Fatalf("%s: %q %v %v", step, gotRole, got, err)
		}
	}
	want("policy off", auth.RoleUser, true)
	exec(`UPDATE users SET status='disabled' WHERE id=$1`, id)
	want("policy off, disabled account", "", false)
	exec(`UPDATE users SET status='active' WHERE id=$1`, id)
	f.activate(t)
	want("may add torrents", auth.RoleUser, true)
	exec(`INSERT INTO user_permissions (user_id, overrides) VALUES ($1, '{"stream":false}')`, id)
	want("not in the collection", auth.RoleUser, false)
	f.hold(t, "library", id, heldHash)
	want("in the collection", auth.RoleUser, true)
	exec(`UPDATE user_permissions SET overrides='{"play":false}' WHERE user_id=$1`, id)
	want("may not play", auth.RoleUser, false)
	exec(`UPDATE users SET status='disabled' WHERE id=$1`, id)
	want("disabled account", "", false)

	_ = f.svc.DB.Close()
	f.svc.Invalidate()
	if _, ok, err := f.svc.CastAllowed(t.Context(), c, heldHash); ok || err == nil {
		t.Fatalf("an unreadable policy is an error, not an answer: %v %v", ok, err)
	}
}
