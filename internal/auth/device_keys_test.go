package auth

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/lgldsilva/jackui/internal/dbtest"
)

func newDeviceStore(t *testing.T) *Store {
	t.Helper()
	pool := dbtest.NewDB(t)
	dbtest.SeedUsers(t, pool, 1, 2)
	s, err := New(pool)
	if err != nil {
		t.Fatal(err)
	}
	return s
}

func mustDeviceKey(t *testing.T, s *Store, uid int, deviceID string) (string, int64) {
	t.Helper()
	k, id, err := s.CreateDeviceKey(context.Background(), uid, DeviceKeyMeta{DeviceID: deviceID, Name: "Sala", Model: "Shield", IP: "10.0.0.5"})
	if err != nil {
		t.Fatalf("CreateDeviceKey: %v", err)
	}
	return k, id
}

func TestDeviceKey_HashedPrefixedAndLookup(t *testing.T) {
	s := newDeviceStore(t)
	plain, id := mustDeviceKey(t, s, 1, "tv-1")
	if !strings.HasPrefix(plain, DeviceKeyPrefix) {
		t.Fatalf("key %q lacks prefix", plain)
	}
	var stored string
	if err := s.db.QueryRow("SELECT key_hash FROM device_keys WHERE id = ?", id).Scan(&stored); err != nil {
		t.Fatal(err)
	}
	if stored == plain || stored != sha256Hex(plain) {
		t.Fatal("key must be stored as its SHA-256, never in clear")
	}
	k, err := s.LookupDeviceKey(context.Background(), plain)
	if err != nil || k.UserID != 1 || k.DeviceID != "tv-1" || k.Username != "testuser1" {
		t.Fatalf("lookup = %+v, %v", k, err)
	}
	for _, bad := range []string{"", "nope", DeviceKeyPrefix + "unknown"} {
		if _, err := s.LookupDeviceKey(context.Background(), bad); !errors.Is(err, ErrDeviceKeyInvalid) {
			t.Fatalf("LookupDeviceKey(%q) err = %v", bad, err)
		}
	}
	if st, role, err := s.UseDeviceKey(context.Background(), id, "10.0.0.6"); err != nil || st != StatusActive || role == "" {
		t.Fatalf("UseDeviceKey = %q %q %v", st, role, err)
	}
	k, _ = s.LookupDeviceKey(context.Background(), plain)
	if k.LastUsedAt == nil || k.LastIP != "10.0.0.6" {
		t.Fatalf("touch not recorded: %+v", k)
	}
}

func TestDeviceKey_RepairReplacesSameUserOnly(t *testing.T) {
	s := newDeviceStore(t)
	old, _ := mustDeviceKey(t, s, 1, "tv-1")
	other, _ := mustDeviceKey(t, s, 2, "tv-1")
	fresh, freshID := mustDeviceKey(t, s, 1, "tv-1")
	if _, err := s.LookupDeviceKey(context.Background(), old); err == nil {
		t.Fatal("re-pairing the same user must revoke the previous key")
	}
	for _, k := range []string{other, fresh} {
		if _, err := s.LookupDeviceKey(context.Background(), k); err != nil {
			t.Fatalf("key should stay valid: %v", err)
		}
	}
	profiles, err := s.DeviceProfiles(context.Background(), freshID)
	if err != nil || len(profiles) != 2 {
		t.Fatalf("profiles = %+v, %v", profiles, err)
	}
	own, _ := s.ListDeviceKeys(context.Background(), 1)
	all, _ := s.ListDeviceKeys(context.Background(), -1)
	if len(own) != 1 || len(all) != 2 {
		t.Fatalf("list own=%d all=%d", len(own), len(all))
	}
}

func TestDeviceKey_RevokeOwnership(t *testing.T) {
	s := newDeviceStore(t)
	plain, id := mustDeviceKey(t, s, 1, "tv-1")
	if err := s.RevokeDeviceKey(context.Background(), id, 2); !errors.Is(err, ErrDeviceKeyNotFound) {
		t.Fatalf("foreign revoke err = %v", err)
	}
	if err := s.RevokeDeviceKey(context.Background(), id, 1); err != nil {
		t.Fatal(err)
	}
	if _, err := s.LookupDeviceKey(context.Background(), plain); err == nil {
		t.Fatal("revoked key still resolves")
	}
	if err := s.RevokeDeviceKey(context.Background(), id, -1); !errors.Is(err, ErrDeviceKeyNotFound) {
		t.Fatalf("double revoke err = %v", err)
	}
	_, id2 := mustDeviceKey(t, s, 2, "tv-2")
	if err := s.RevokeDeviceKey(context.Background(), id2, -1); err != nil {
		t.Fatalf("admin revoke: %v", err)
	}
}

func TestDeviceKey_PINLifecycleAndLockout(t *testing.T) {
	s := newDeviceStore(t)
	plain, id := mustDeviceKey(t, s, 1, "tv-1")
	now := time.Now()
	k, _ := s.LookupDeviceKey(context.Background(), plain)
	if err := s.CheckDevicePIN(context.Background(), k, "", now); err != nil {
		t.Fatalf("no PIN set must pass: %v", err)
	}
	for _, bad := range []string{"12", "1234567", "12a4"} {
		if err := s.SetDevicePIN(context.Background(), id, 1, bad); !errors.Is(err, ErrDevicePINFormat) {
			t.Fatalf("SetDevicePIN(%q) err = %v", bad, err)
		}
	}
	if err := s.SetDevicePIN(context.Background(), id, 2, "1234"); !errors.Is(err, ErrDeviceKeyNotFound) {
		t.Fatalf("foreign PIN set err = %v", err)
	}
	if err := s.SetDevicePIN(context.Background(), id, 1, "1234"); err != nil {
		t.Fatal(err)
	}
	k, _ = s.LookupDeviceKey(context.Background(), plain)
	if !k.HasPIN {
		t.Fatal("HasPIN not reported")
	}
	if err := s.CheckDevicePIN(context.Background(), k, "", now); !errors.Is(err, ErrDevicePINRequired) {
		t.Fatalf("missing PIN err = %v", err)
	}
	if err := s.CheckDevicePIN(context.Background(), k, "1234", now); err != nil {
		t.Fatalf("right PIN: %v", err)
	}
	var err error
	for i := 0; i < devicePINMaxFailures; i++ {
		k, _ = s.LookupDeviceKey(context.Background(), plain)
		err = s.CheckDevicePIN(context.Background(), k, "9999", now)
	}
	if !errors.Is(err, ErrDevicePINLocked) {
		t.Fatalf("after %d misses err = %v, want locked", devicePINMaxFailures, err)
	}
	k, _ = s.LookupDeviceKey(context.Background(), plain)
	if err := s.CheckDevicePIN(context.Background(), k, "1234", now); !errors.Is(err, ErrDevicePINLocked) {
		t.Fatalf("locked profile accepted the right PIN: %v", err)
	}
	if err := s.CheckDevicePIN(context.Background(), k, "1234", now.Add(devicePINLockWindow+time.Second)); err != nil {
		t.Fatalf("lock must expire: %v", err)
	}
	if err := s.SetDevicePIN(context.Background(), id, 1, ""); err != nil {
		t.Fatal(err)
	}
	k, _ = s.LookupDeviceKey(context.Background(), plain)
	if k.HasPIN {
		t.Fatal("clearing the PIN failed")
	}
}

// Revoke-all hits every active key of the user and nobody else's.
func TestRevokeAllDeviceKeys_ScopedToUser(t *testing.T) {
	s := newDeviceStore(t)
	tv, _ := mustDeviceKey(t, s, 1, "tv-1")
	box, _ := mustDeviceKey(t, s, 1, "box-1")
	other, _ := mustDeviceKey(t, s, 2, "tv-1")

	if err := s.RevokeAllDeviceKeys(context.Background(), 1); err != nil {
		t.Fatalf("RevokeAllDeviceKeys: %v", err)
	}
	for _, k := range []string{tv, box} {
		if _, err := s.LookupDeviceKey(context.Background(), k); !errors.Is(err, ErrDeviceKeyInvalid) {
			t.Fatalf("revoked key still resolves: err = %v", err)
		}
	}
	if k, err := s.LookupDeviceKey(context.Background(), other); err != nil || k.UserID != 2 {
		t.Fatalf("another user's key must survive: %+v, %v", k, err)
	}
	if err := s.RevokeAllDeviceKeys(context.Background(), 1); err != nil {
		t.Fatalf("revoking with nothing left must be a no-op: %v", err)
	}
}

// The device-session handler tells a deleted user (401 invalid_device_key)
// from a failing database (503) by this sentinel (#377).
func TestGetUserByID_MissingIsErrUserNotFound(t *testing.T) {
	s := newDeviceStore(t)
	if _, err := s.GetUserByID(context.Background(), 999999); !errors.Is(err, ErrUserNotFound) {
		t.Fatalf("missing user err = %v, want ErrUserNotFound", err)
	}
}

// UseDeviceKey is the liveness check a session is issued on: a revoked key or
// one whose user was deleted is ErrDeviceKeyInvalid and is not stamped.
func TestUseDeviceKey_OnlyLiveKeys(t *testing.T) {
	s := newDeviceStore(t)
	ctx := context.Background()
	_, revoked := mustDeviceKey(t, s, 1, "tv-1")
	_, orphan := mustDeviceKey(t, s, 2, "tv-1")
	if err := s.RevokeDeviceKey(ctx, revoked, -1); err != nil {
		t.Fatal(err)
	}
	if err := s.DeleteUser(ctx, 2); err != nil {
		t.Fatal(err)
	}
	for _, id := range []int64{revoked, orphan, 999} {
		if _, _, err := s.UseDeviceKey(ctx, id, "10.0.0.9"); !errors.Is(err, ErrDeviceKeyInvalid) {
			t.Fatalf("UseDeviceKey(%d) err = %v, want ErrDeviceKeyInvalid", id, err)
		}
	}
	var stamped bool
	if err := s.db.QueryRow("SELECT last_used_at IS NOT NULL FROM device_keys WHERE id = ?", revoked).Scan(&stamped); err != nil || stamped {
		t.Fatalf("a revoked key must not be stamped: stamped=%v err=%v", stamped, err)
	}
}

// DeviceProfiles is scoped by the caller's key and refuses a dead caller,
// even when other profiles on the device are still live.
func TestDeviceProfiles_ByLiveCaller(t *testing.T) {
	s := newDeviceStore(t)
	ctx := context.Background()
	_, caller := mustDeviceKey(t, s, 1, "tv-1")
	_, other := mustDeviceKey(t, s, 2, "tv-1")
	mustDeviceKey(t, s, 2, "tv-2")
	got, err := s.DeviceProfiles(ctx, caller)
	if err != nil || len(got) != 2 || got[0].ID != caller || got[1].ID != other {
		t.Fatalf("profiles = %+v, %v", got, err)
	}
	if err := s.RevokeDeviceKey(ctx, caller, -1); err != nil {
		t.Fatal(err)
	}
	for _, id := range []int64{caller, 999} {
		if got, err := s.DeviceProfiles(ctx, id); !errors.Is(err, ErrDeviceKeyInvalid) || got != nil {
			t.Fatalf("DeviceProfiles(%d) = %+v, %v; want ErrDeviceKeyInvalid", id, got, err)
		}
	}
}

// UseDeviceKey reports the owner's status and role as they are NOW, not as
// they were when the key was looked up.
func TestUseDeviceKey_ReturnsCurrentStatusAndRole(t *testing.T) {
	s := newDeviceStore(t)
	ctx := context.Background()
	_, id := mustDeviceKey(t, s, 1, "tv-1")
	if err := s.SetStatus(ctx, 1, StatusDisabled); err != nil {
		t.Fatal(err)
	}
	if _, err := s.db.ExecContext(ctx, "UPDATE users SET role = ? WHERE id = 1", string(RoleGuest)); err != nil {
		t.Fatal(err)
	}
	st, role, err := s.UseDeviceKey(ctx, id, "10.0.0.9")
	if err != nil || st != StatusDisabled || role != RoleGuest {
		t.Fatalf("UseDeviceKey = %q %q %v, want disabled guest", st, role, err)
	}
}

// UseDeviceKey stamps last_used_at/last_ip only for an active (or legacy-empty)
// account: a
// pending, disabled or unknown status is refused by the caller, and a refused
// attempt is not a use. The current status/role are still returned.
func TestUseDeviceKey_InactiveUserIsNotStamped(t *testing.T) {
	for _, st := range []Status{StatusDisabled, StatusPending, "suspended"} {
		t.Run(string(st), func(t *testing.T) {
			s := newDeviceStore(t)
			plain, id := mustDeviceKey(t, s, 1, "tv-1")
			if _, err := s.db.Exec("UPDATE users SET status = ? WHERE id = 1", st); err != nil {
				t.Fatal(err)
			}
			got, role, err := s.UseDeviceKey(context.Background(), id, "10.0.0.7")
			if err != nil || got != st || role == "" {
				t.Fatalf("UseDeviceKey = %q %q %v, want status %q", got, role, err, st)
			}
			k, err := s.LookupDeviceKey(context.Background(), plain)
			if err != nil {
				t.Fatal(err)
			}
			if k.LastUsedAt != nil || k.LastIP == "10.0.0.7" {
				t.Fatalf("refused use stamped: %+v", k)
			}
		})
	}
}

// The legacy empty status counts as active: its use is still stamped.
func TestUseDeviceKey_LegacyEmptyStatusIsStamped(t *testing.T) {
	s := newDeviceStore(t)
	plain, id := mustDeviceKey(t, s, 1, "tv-1")
	if _, err := s.db.Exec("UPDATE users SET status = '' WHERE id = 1"); err != nil {
		t.Fatal(err)
	}
	if st, _, err := s.UseDeviceKey(context.Background(), id, "10.0.0.8"); err != nil || st != StatusLegacyActive {
		t.Fatalf("UseDeviceKey = %q %v", st, err)
	}
	if k, err := s.LookupDeviceKey(context.Background(), plain); err != nil || k.LastUsedAt == nil || k.LastIP != "10.0.0.8" {
		t.Fatalf("legacy-active use not stamped: %+v %v", k, err)
	}
}
