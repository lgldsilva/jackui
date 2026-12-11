package auth

import (
	"context"
	"database/sql"
	"errors"
	"time"

	"golang.org/x/crypto/bcrypt"
)

// Profile-PIN enforcement for paired device keys (#201, #377).

// CheckDevicePIN enforces the profile PIN of k (no-op when none is set),
// counting failures and locking after devicePINMaxFailures. The attempt is
// charged in the database BEFORE the PIN is compared, so parallel guesses
// cannot all read the same counter and slip past the limit.
func (s *Store) CheckDevicePIN(ctx context.Context, k *DeviceKey, pin string, now time.Time) error {
	if !k.HasPIN {
		return nil
	}
	if pin == "" {
		if k.pinLocked != nil && now.Before(*k.pinLocked) {
			return ErrDevicePINLocked
		}
		return ErrDevicePINRequired
	}
	locked, err := s.chargeDevicePINAttempt(ctx, k.ID, now)
	if err != nil {
		return err
	}
	if bcrypt.CompareHashAndPassword([]byte(k.pinHash), []byte(pin)) == nil {
		// Revoked between the charge and here: the right PIN of a dead key
		// still opens nothing.
		err := expectOneRow(s.db.ExecContext(ctx,
			"UPDATE device_keys SET pin_failures = 0, pin_locked_until = NULL WHERE id = ? AND revoked_at IS NULL", k.ID))
		if errors.Is(err, ErrDeviceKeyNotFound) {
			return ErrDeviceKeyInvalid
		}
		return err
	}
	if locked {
		return ErrDevicePINLocked
	}
	return ErrDevicePINInvalid
}

// chargeDevicePINAttempt atomically counts one attempt against key id and
// reports whether it was the one that tripped the lock. A key that is already
// locked matches no row and yields ErrDevicePINLocked without being charged;
// the row lock serialises concurrent callers, each re-checking the predicate.
// A key revoked (or deleted with its user) since the caller looked it up also
// matches no row: that is ErrDeviceKeyInvalid, so the device drops the key
// instead of waiting out a lock that will never open.
func (s *Store) chargeDevicePINAttempt(ctx context.Context, id int64, now time.Time) (bool, error) {
	var locked bool
	err := s.db.QueryRowContext(ctx,
		`UPDATE device_keys SET
			pin_failures = CASE WHEN pin_failures + 1 >= ? THEN 0 ELSE pin_failures + 1 END,
			pin_locked_until = CASE WHEN pin_failures + 1 >= ? THEN CAST(? AS TIMESTAMPTZ) END
		WHERE id = ? AND revoked_at IS NULL AND (pin_locked_until IS NULL OR pin_locked_until <= ?)
		RETURNING pin_locked_until IS NOT NULL`,
		devicePINMaxFailures, devicePINMaxFailures, now.Add(devicePINLockWindow).UTC(), id, now.UTC(),
	).Scan(&locked)
	if errors.Is(err, sql.ErrNoRows) {
		return false, s.unchargedPINError(ctx, id)
	}
	return locked, err
}

// unchargedPINError tells why a PIN charge matched no row: the key is gone
// (ErrDeviceKeyInvalid) or it is still alive and locked (ErrDevicePINLocked).
func (s *Store) unchargedPINError(ctx context.Context, id int64) error {
	var alive bool
	if err := s.db.QueryRowContext(ctx,
		"SELECT EXISTS(SELECT 1 FROM device_keys WHERE id = ? AND revoked_at IS NULL)", id,
	).Scan(&alive); err != nil {
		return err
	}
	if !alive {
		return ErrDeviceKeyInvalid
	}
	return ErrDevicePINLocked
}

func validPIN(pin string) bool {
	if len(pin) < 4 || len(pin) > 6 {
		return false
	}
	for _, r := range pin {
		if r < '0' || r > '9' {
			return false
		}
	}
	return true
}
