package access

import (
	"testing"

	"github.com/lgldsilva/jackui/internal/auth"
)

func TestProfileCeilings(t *testing.T) {
	for _, c := range []struct {
		role    auth.Role
		action  string
		allowed bool
	}{
		{"guest", "play", true}, {"guest", "stream", false}, {"guest", "downloads", false},
		{"user", "admin", false}, {"admin", "admin", true}, {"other", "play", false},
		{"user", "watch", true}, {"guest", "admin", false},
	} {
		if permissions(c.role, map[string]bool{c.action: true})[c.action] != c.allowed {
			t.Errorf("%s %s", c.role, c.action)
		}
	}
}

func TestDefaultsMatchTheApprovedMatrix(t *testing.T) {
	want := map[auth.Role][]string{
		auth.RoleAdmin: Keys,
		auth.RoleUser:  {Play, Search, Stream, Downloads, Files, Export, Lists, History, Share, Drive},
		auth.RoleGuest: {Play},
	}
	for role, keys := range want {
		got := permissions(role, nil)
		allowed := set(keys...)
		for _, k := range Keys {
			if got[k] != allowed[k] {
				t.Errorf("%s/%s = %v", role, k, got[k])
			}
		}
	}
}

func TestDenyOverrideAlwaysLowers(t *testing.T) {
	for _, role := range []auth.Role{auth.RoleAdmin, auth.RoleUser, auth.RoleGuest} {
		for _, k := range Keys {
			if permissions(role, map[string]bool{k: false})[k] {
				t.Errorf("%s: deny on %s did not lower", role, k)
			}
		}
	}
}

func TestEffectiveSessionsAndStatus(t *testing.T) {
	admin := Subject{Role: auth.RoleAdmin, Status: auth.StatusActive}
	if !Effective(admin, true)[Admin] {
		t.Fatal("interactive admin lost admin")
	}
	admin.Device = true
	got := Effective(admin, true)
	for _, k := range []string{Admin, Drive, Share, Watch} {
		if got[k] {
			t.Errorf("device kept %s", k)
		}
	}
	if !got[Play] || !got[Downloads] {
		t.Error("device must keep the profile's ordinary operations")
	}
	for _, st := range []auth.Status{auth.StatusPending, auth.StatusDisabled, "weird"} {
		for _, active := range []bool{true, false} {
			for k, v := range Effective(Subject{Role: auth.RoleAdmin, Status: st}, active) {
				if v {
					t.Errorf("status %q active=%v kept %s", st, active, k)
				}
			}
		}
	}
	legacyGuest := Effective(Subject{Role: auth.RoleGuest, Status: auth.StatusLegacyActive}, false)
	if !legacyGuest[Search] || !legacyGuest[Stream] || legacyGuest[Admin] {
		t.Errorf("legacy guest view wrong: %v", legacyGuest)
	}
	if Effective(Subject{Role: auth.RoleGuest, Status: auth.StatusActive, Overrides: map[string]bool{Search: true}}, true)[Search] {
		t.Error("guest override escaped the ceiling")
	}
}

func TestCleanOverridesRejectsUnknownKeys(t *testing.T) {
	out, bad := CleanOverrides(map[string]bool{"play": true, "zz": false, "Admin": true})
	if len(out) != 1 || !out["play"] || len(bad) != 2 || bad[0] != "Admin" || bad[1] != "zz" {
		t.Fatalf("out=%v bad=%v", out, bad)
	}
}
