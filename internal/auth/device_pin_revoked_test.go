package auth

import (
	"context"
	"errors"
	"testing"
	"time"
)

// Regression (#377 follow-up): a key revoked (or whose user was deleted) after
// LookupDeviceKey but before its PIN is charged must answer ErrDeviceKeyInvalid
// — the only error on which a TV drops its key — never "locked" (429) and
// never accept the PIN of a dead key.
func TestCheckDevicePIN_KeyGoneAfterLookup(t *testing.T) {
	ctx := context.Background()
	kill := map[string]func(t *testing.T, s *Store, id int64){
		"revoked": func(t *testing.T, s *Store, id int64) {
			if err := s.RevokeDeviceKey(ctx, id, -1); err != nil {
				t.Fatal(err)
			}
		},
		"user deleted": func(t *testing.T, s *Store, _ int64) {
			if err := s.DeleteUser(ctx, 1); err != nil {
				t.Fatal(err)
			}
		},
	}
	for name, killKey := range kill {
		for _, pin := range []string{"1234", "9999"} {
			t.Run(name+"/pin="+pin, func(t *testing.T) {
				s, plain := pinnedDeviceKey(t)
				k, err := s.LookupDeviceKey(ctx, plain)
				if err != nil {
					t.Fatal(err)
				}
				killKey(t, s, k.ID)
				if err := s.CheckDevicePIN(ctx, k, pin, time.Now()); !errors.Is(err, ErrDeviceKeyInvalid) {
					t.Fatalf("CheckDevicePIN on a dead key = %v, want ErrDeviceKeyInvalid", err)
				}
			})
		}
	}
}

// The same race while the profile is locked: the charge matches no row either
// way, and revocation must win over the lock.
func TestCheckDevicePIN_RevokedWhileLockedIsInvalidNotLocked(t *testing.T) {
	ctx := context.Background()
	s, plain := pinnedDeviceKey(t)
	now := time.Now()
	k, err := s.LookupDeviceKey(ctx, plain)
	if err != nil {
		t.Fatal(err)
	}
	for i := 0; i < devicePINMaxFailures; i++ {
		_ = s.CheckDevicePIN(ctx, k, "9999", now)
	}
	if err := s.CheckDevicePIN(ctx, k, "9999", now); !errors.Is(err, ErrDevicePINLocked) {
		t.Fatalf("precondition: profile should be locked, got %v", err)
	}
	if err := s.RevokeDeviceKey(ctx, k.ID, -1); err != nil {
		t.Fatal(err)
	}
	if err := s.CheckDevicePIN(ctx, k, "1234", now); !errors.Is(err, ErrDeviceKeyInvalid) {
		t.Fatalf("revoked locked key = %v, want ErrDeviceKeyInvalid", err)
	}
}

// A live locked key still reports "locked" (the disambiguation must not turn
// every no-row charge into "invalid key").
func TestCheckDevicePIN_LiveLockedKeyStaysLocked(t *testing.T) {
	ctx := context.Background()
	s, plain := pinnedDeviceKey(t)
	now := time.Now()
	k, err := s.LookupDeviceKey(ctx, plain)
	if err != nil {
		t.Fatal(err)
	}
	for i := 0; i < devicePINMaxFailures; i++ {
		_ = s.CheckDevicePIN(ctx, k, "9999", now)
	}
	if err := s.CheckDevicePIN(ctx, k, "1234", now); !errors.Is(err, ErrDevicePINLocked) {
		t.Fatalf("live locked key = %v, want ErrDevicePINLocked", err)
	}
}
