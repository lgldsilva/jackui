package auth

import (
	"context"
	"database/sql"
	"errors"
	"strings"
	"time"
)

// DeviceKeyPrefix marks JackUI device keys so they are recognisable in logs,
// password managers and secret scanners.
const DeviceKeyPrefix = "jkd_"

// DevicePrefix is the Authorization scheme a paired device uses to present its
// key: "Authorization: Device jkd_…".
const DevicePrefix = "Device "

// AMRDevice is the Claims.AMR value of access tokens minted from a device key.
// Those tokens are denied admin-only and account-security routes.
const AMRDevice = "device"

// Device-key PIN lockout: after devicePINMaxFailures wrong PINs the profile is
// locked for devicePINLockWindow (persisted, so a restart doesn't reset it).
const (
	devicePINMaxFailures = 5
	devicePINLockWindow  = 15 * time.Minute
)

var (
	ErrDeviceKeyInvalid  = errors.New("invalid device key")
	ErrDeviceKeyNotFound = errors.New("device key not found")
	ErrDevicePINRequired = errors.New("pin required")
	ErrDevicePINInvalid  = errors.New("invalid pin")
	ErrDevicePINLocked   = errors.New("pin locked")
	ErrDevicePINFormat   = errors.New("pin must be 4 to 6 digits")
)

// DeviceKey is the public view of a paired device credential (never the key).
type DeviceKey struct {
	ID         int64      `json:"id"`
	UserID     int        `json:"userId"`
	Username   string     `json:"username,omitempty"`
	DeviceID   string     `json:"deviceId"`
	Name       string     `json:"name"`
	Model      string     `json:"model"`
	HasPIN     bool       `json:"hasPin"`
	CreatedAt  time.Time  `json:"createdAt"`
	LastUsedAt *time.Time `json:"lastUsedAt,omitempty"`
	LastIP     string     `json:"lastIp"`
	pinHash    string
	pinFails   int
	pinLocked  *time.Time
}

// DeviceKeyMeta describes the device a key is issued to.
type DeviceKeyMeta struct {
	DeviceID string
	Name     string
	Model    string
	IP       string
}

const deviceKeyCols = `k.id, k.user_id, u.username, k.device_id, k.name, k.model, k.pin_hash,
	k.pin_failures, k.pin_locked_until, k.created_at, k.last_used_at, k.last_ip`

// deviceKeySelect is the shared SELECT…JOIN…WHERE prefix. Callers append only
// the predicate (and any ORDER BY) so the column list and "SELECT " live once.
const deviceKeySelect = "SELECT " + deviceKeyCols +
	" FROM device_keys k JOIN users u ON u.id = k.user_id WHERE "

type rowScanner interface{ Scan(dest ...any) error }

func scanDeviceKey(r rowScanner) (*DeviceKey, error) {
	var k DeviceKey
	var lastUsed, locked sql.NullTime
	if err := r.Scan(&k.ID, &k.UserID, &k.Username, &k.DeviceID, &k.Name, &k.Model, &k.pinHash,
		&k.pinFails, &locked, &k.CreatedAt, &lastUsed, &k.LastIP); err != nil {
		return nil, err
	}
	if lastUsed.Valid {
		k.LastUsedAt = &lastUsed.Time
	}
	if locked.Valid {
		k.pinLocked = &locked.Time
	}
	k.HasPIN = k.pinHash != ""
	return &k, nil
}

// CreateDeviceKey issues a fresh key for (meta.DeviceID, userID), revoking any
// previous active key of the same pair (re-pairing replaces). Returns the plain
// key — shown once, only its hash is stored.
func (s *Store) CreateDeviceKey(ctx context.Context, userID int, meta DeviceKeyMeta) (string, int64, error) {
	raw, err := randomToken(32)
	if err != nil {
		return "", 0, err
	}
	plain := DeviceKeyPrefix + raw
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return "", 0, err
	}
	defer func() { _ = tx.Rollback() }()
	if _, err := tx.ExecContext(ctx,
		"UPDATE device_keys SET revoked_at = now() WHERE device_id = ? AND user_id = ? AND revoked_at IS NULL",
		meta.DeviceID, userID,
	); err != nil {
		return "", 0, err
	}
	var id int64
	if err := tx.QueryRowContext(ctx,
		"INSERT INTO device_keys(user_id, device_id, name, model, key_hash, last_ip) VALUES(?, ?, ?, ?, ?, ?) RETURNING id",
		userID, meta.DeviceID, meta.Name, meta.Model, sha256Hex(plain), meta.IP,
	).Scan(&id); err != nil {
		return "", 0, err
	}
	return plain, id, tx.Commit()
}

// LookupDeviceKey resolves an active (non-revoked) key. Does not touch usage
// stamps — see UseDeviceKey.
func (s *Store) LookupDeviceKey(ctx context.Context, plain string) (*DeviceKey, error) {
	if !strings.HasPrefix(plain, DeviceKeyPrefix) {
		return nil, ErrDeviceKeyInvalid
	}
	k, err := scanDeviceKey(s.db.QueryRowContext(ctx,
		deviceKeySelect+"k.key_hash = ? AND k.revoked_at IS NULL",
		sha256Hex(plain),
	))
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrDeviceKeyInvalid
	}
	return k, err
}

// UseDeviceKey records a use of key id (last_used_at / last_ip) and is the
// liveness check a session is issued on: one statement that matches only a
// key still active, so a revocation (or the user's deletion, which cascades)
// committed since LookupDeviceKey yields ErrDeviceKeyInvalid. It returns the
// owner's CURRENT status and role, read in the same statement, so a disable or
// role change since the user was loaded is not signed from a stale copy. A
// change committed after it is ordered after the session, like any later one.
// (Only the key row is locked: a disable committing while this waits on a
// concurrent revoke of the same key may be read as the old status — that
// revoke then wins with ErrDeviceKeyInvalid anyway.) last_used_at/last_ip are
// stamped only for an active (or legacy-empty) owner: any other status is
// refused by the caller, and a refused attempt is not a use.
func (s *Store) UseDeviceKey(ctx context.Context, id int64, ip string) (Status, Role, error) {
	var status Status
	var role Role
	err := s.db.QueryRowContext(ctx,
		`UPDATE device_keys k SET
			last_used_at = CASE WHEN u.status IN (?, ?) THEN now() ELSE k.last_used_at END,
			last_ip = CASE WHEN u.status IN (?, ?) THEN ? ELSE k.last_ip END
		FROM users u
		WHERE k.id = ? AND k.revoked_at IS NULL AND u.id = k.user_id
		RETURNING u.status, u.role`, StatusActive, StatusLegacyActive, StatusActive, StatusLegacyActive, ip, id,
	).Scan(&status, &role)
	if errors.Is(err, sql.ErrNoRows) {
		return "", "", ErrDeviceKeyInvalid
	}
	return status, role, err
}

// ListDeviceKeys returns active keys. userID < 0 lists every user's keys (admin).
func (s *Store) ListDeviceKeys(ctx context.Context, userID int) ([]DeviceKey, error) {
	q := deviceKeySelect + "k.revoked_at IS NULL"
	args := []any{}
	if userID >= 0 {
		q += " AND k.user_id = ?"
		args = append(args, userID)
	}
	return s.queryDeviceKeys(ctx, q+" ORDER BY k.device_id, k.created_at", args...)
}

// DeviceProfiles lists the active keys sharing the device of key callerID (the
// TV's profile picker). The caller's own liveness is read in the same
// statement: a live caller always lists itself, so no row means it was
// revoked (or its user deleted) since it was looked up — ErrDeviceKeyInvalid.
func (s *Store) DeviceProfiles(ctx context.Context, callerID int64) ([]DeviceKey, error) {
	keys, err := s.queryDeviceKeys(ctx,
		deviceKeySelect+`k.revoked_at IS NULL AND k.device_id =
			(SELECT c.device_id FROM device_keys c WHERE c.id = ? AND c.revoked_at IS NULL)
		ORDER BY u.username`,
		callerID,
	)
	if err == nil && len(keys) == 0 {
		return nil, ErrDeviceKeyInvalid
	}
	return keys, err
}

func (s *Store) queryDeviceKeys(ctx context.Context, q string, args ...any) ([]DeviceKey, error) {
	rows, err := s.db.QueryContext(ctx, q, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []DeviceKey{}
	for rows.Next() {
		k, err := scanDeviceKey(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, *k)
	}
	return out, rows.Err()
}

// RevokeDeviceKey revokes key id. ownerID < 0 = admin (any owner); otherwise
// only the owner's own key matches, so a foreign id is indistinguishable from
// a missing one (ErrDeviceKeyNotFound).
func (s *Store) RevokeDeviceKey(ctx context.Context, id int64, ownerID int) error {
	q := "UPDATE device_keys SET revoked_at = now() WHERE id = ? AND revoked_at IS NULL"
	args := []any{id}
	if ownerID >= 0 {
		q += " AND user_id = ?"
		args = append(args, ownerID)
	}
	return expectOneRow(s.db.ExecContext(ctx, q, args...))
}

// RevokeAllDeviceKeys revokes every paired device of a user. A device key
// never expires and mints fresh tokens on its own, so it has to die together
// with the refresh sessions whenever the password is (re)set.
func (s *Store) RevokeAllDeviceKeys(ctx context.Context, userID int) error {
	return revokeAllDeviceKeys(ctx, s.db, userID)
}

func revokeAllDeviceKeys(ctx context.Context, q dbQuerier, userID int) error {
	_, err := q.ExecContext(ctx, "UPDATE device_keys SET revoked_at = CURRENT_TIMESTAMP WHERE user_id = ? AND revoked_at IS NULL", userID)
	return err
}

// SetDevicePIN sets (or with pin == "" clears) the profile PIN of the owner's key.
func (s *Store) SetDevicePIN(ctx context.Context, id int64, ownerID int, pin string) error {
	hash := ""
	if pin != "" {
		if !validPIN(pin) {
			return ErrDevicePINFormat
		}
		b, err := hashCredential(ctx, pin)
		if err != nil {
			return err
		}
		hash = string(b)
	}
	return expectOneRow(s.db.ExecContext(ctx,
		"UPDATE device_keys SET pin_hash = ?, pin_failures = 0, pin_locked_until = NULL WHERE id = ? AND user_id = ? AND revoked_at IS NULL",
		hash, id, ownerID,
	))
}

func expectOneRow(res sql.Result, err error) error {
	if err != nil {
		return err
	}
	n, err := res.RowsAffected()
	if err != nil {
		return err
	}
	if n == 0 {
		return ErrDeviceKeyNotFound
	}
	return nil
}
