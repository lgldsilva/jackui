package auth

import (
	"context"
	"testing"
	"time"
)

// A guest invite must create a guest, never the caller's broader default.
func TestInviteCarriesItsProfile(t *testing.T) {
	s := newTestStore(t)
	ctx := context.Background()
	for _, c := range []struct {
		role Role
		want Role
	}{{RoleGuest, RoleGuest}, {RoleUser, RoleUser}} {
		inv, err := s.CreateInvite(ctx, "", c.role, time.Hour)
		if err != nil {
			t.Fatal(err)
		}
		id, err := s.CreateUserWithInvite(ctx, inv, "inv-"+string(c.role), "", "pw-123456", RoleUser)
		if err != nil {
			t.Fatal(err)
		}
		u, err := s.GetUserByID(ctx, id)
		if err != nil || u.Role != c.want {
			t.Fatalf("%s invite created %q (%v)", c.role, u.Role, err)
		}
	}
	if _, err := s.CreateInvite(ctx, "", RoleAdmin, time.Hour); err == nil {
		t.Fatal("admin invites must be refused")
	}
	// A guest default is never widened by a user invite.
	inv, _ := s.CreateInvite(ctx, "", RoleUser, time.Hour)
	id, err := s.CreateUserWithInvite(ctx, inv, "inv-narrow", "", "pw-123456", RoleGuest)
	if err != nil {
		t.Fatal(err)
	}
	if u, _ := s.GetUserByID(ctx, id); u.Role != RoleGuest {
		t.Fatalf("widened to %q", u.Role)
	}
}
