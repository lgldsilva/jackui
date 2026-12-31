package auth

import (
	"context"
	"crypto/rand"
	"database/sql"
	"errors"
	"strings"
	"sync"
)

// TOTPReplayCache is a process-local memory of the newest TOTP step each user
// has already spent. A code that matched at step N is burnt: N and anything
// older can never validate again, so an observed code can't be replayed within
// its ±1 window. Deliberately in-memory only: restarts clear it and each
// process enforces its own (a multi-instance deployment would need a shared
// store — this single-binary app has exactly one).
type TOTPReplayCache struct {
	mu   sync.Mutex
	last map[int]uint64
}

// NewTOTPReplayCache returns an empty replay cache.
func NewTOTPReplayCache() *TOTPReplayCache {
	return &TOTPReplayCache{last: make(map[int]uint64)}
}

// Allow reports whether a code for userID that matched at `step` may be
// accepted, recording it when so. A step equal to or older than the user's
// last accepted step is a replay → false.
func (c *TOTPReplayCache) Allow(userID int, step uint64) bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.last == nil {
		c.last = make(map[int]uint64)
	}
	if last, ok := c.last[userID]; ok && step <= last {
		return false
	}
	c.last[userID] = step
	return true
}

// ValidateTOTPForUser validates a login TOTP and enforces single use per step:
// a code that just logged the user in cannot do so again until the next 30s
// window. Zero-value Stores (built without New — tests only) skip the replay
// memory.
func (s *Store) ValidateTOTPForUser(userID int, secret, code string) bool {
	step, ok := validateTOTPStep(secret, code)
	if !ok {
		return false
	}
	if s.totpReplay == nil {
		return true
	}
	return s.totpReplay.Allow(userID, step)
}

// ─── MFA backup codes ───────────────────────────────────────────────────────

const (
	errHashPassword = "hash password: %w"
)

// backupCodeAlphabet excludes visually ambiguous characters (0/o, 1/l/i).
const backupCodeAlphabet = "abcdefghjkmnpqrstuvwxyz23456789"

// normalizeBackupCode lowercases and strips separators so "ABCD-EFGH" and
// "abcdefgh" hash identically — users mistype dashes/case.
func normalizeBackupCode(s string) string {
	var b strings.Builder
	for _, r := range strings.ToLower(s) {
		if (r >= 'a' && r <= 'z') || (r >= '0' && r <= '9') {
			// The filter above leaves only ASCII, so WriteRune emits exactly
			// the same single byte a byte(r) append would — with no conversion.
			b.WriteRune(r)
		}
	}
	return b.String()
}

var (
	// ErrTOTPEnabled: MFA is on, so enrollment may not touch it. The way out is
	// DisableTOTP, whose route asks for the password.
	ErrTOTPEnabled = errors.New("MFA is already enabled: disable it first")
	// ErrTOTPSecretChanged: another enrollment replaced the confirmed secret.
	ErrTOTPSecretChanged = errors.New("MFA enrollment changed: start again")
)

// SetTOTPSecret stores a (not-yet-enabled) TOTP secret during enrollment. The
// condition is in the UPDATE itself: a session alone must never replace, and
// so switch off, a second factor in force.
func (s *Store) SetTOTPSecret(ctx context.Context, userID int, secret string) error {
	res, err := s.db.ExecContext(ctx, "UPDATE users SET totp_secret = ? WHERE id = ? AND totp_enabled = 0", secret, userID)
	if err != nil {
		return err
	}
	return requireOneRow(res, ErrTOTPEnabled)
}

// requireOneRow turns an UPDATE whose condition did not hold into refused.
func requireOneRow(res sql.Result, refused error) error {
	n, err := res.RowsAffected()
	if err == nil && n == 0 {
		return refused
	}
	return err
}

// GetTOTPSecret returns the stored secret + whether MFA is enabled.
func (s *Store) GetTOTPSecret(ctx context.Context, userID int) (secret string, enabled bool, err error) {
	var en int
	err = s.db.QueryRowContext(ctx, "SELECT totp_secret, totp_enabled FROM users WHERE id = ?", userID).Scan(&secret, &en)
	return secret, en == 1, err
}

// EnableTOTP marks MFA active (after the user confirms a code during enrollment).
func (s *Store) EnableTOTP(ctx context.Context, userID int) error {
	_, err := s.db.ExecContext(ctx, "UPDATE users SET totp_enabled = 1 WHERE id = ?", userID)
	return err
}

// DisableTOTP clears the secret + disables MFA, and drops any backup codes
// (they're meaningless once MFA is off).
func (s *Store) DisableTOTP(ctx context.Context, userID int) error {
	// One transaction: a cancellation between the two statements must not
	// leave MFA off with live backup codes (or the reverse).
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()
	if _, err := tx.ExecContext(ctx, "UPDATE users SET totp_secret = '', totp_enabled = 0 WHERE id = ?", userID); err != nil {
		return err
	}
	if _, err := tx.ExecContext(ctx, "DELETE FROM mfa_backup_codes WHERE user_id = ?", userID); err != nil {
		return err
	}
	return tx.Commit()
}

// randomCode is a seam so tests can fail the code-minting step.
var randomCode = randomFromAlphabet

// GenerateBackupCodes replaces a user's backup codes with n fresh ones and
// returns the PLAINTEXT (formatted "xxxx-xxxx") — shown once, never recoverable.
func (s *Store) GenerateBackupCodes(ctx context.Context, userID, n int) ([]string, error) {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return nil, err
	}
	defer func() { _ = tx.Rollback() }()
	out, err := replaceBackupCodes(ctx, tx, userID, n)
	if err != nil {
		return nil, err
	}
	if err := tx.Commit(); err != nil {
		return nil, err
	}
	return out, nil
}

// EnableTOTPWithBackupCodes turns MFA on and mints the recovery codes in ONE
// transaction: both apply or neither does, so a failure while minting codes can
// never leave MFA enabled with nothing to recover with. secret is the one the
// user confirmed: MFA is not enabled with any other, nor enabled twice.
func (s *Store) EnableTOTPWithBackupCodes(ctx context.Context, userID int, secret string, n int) ([]string, error) {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return nil, err
	}
	defer func() { _ = tx.Rollback() }()
	res, err := tx.ExecContext(ctx, "UPDATE users SET totp_enabled = 1 WHERE id = ? AND totp_enabled = 0 AND totp_secret = ?", userID, secret)
	if err != nil {
		return nil, err
	}
	if err := requireOneRow(res, ErrTOTPSecretChanged); err != nil {
		return nil, err
	}
	out, err := replaceBackupCodes(ctx, tx, userID, n)
	if err != nil {
		return nil, err
	}
	if err := tx.Commit(); err != nil {
		return nil, err
	}
	return out, nil
}

func replaceBackupCodes(ctx context.Context, q dbQuerier, userID, n int) ([]string, error) {
	if _, err := q.ExecContext(ctx, "DELETE FROM mfa_backup_codes WHERE user_id = ?", userID); err != nil {
		return nil, err
	}
	out := make([]string, 0, n)
	for i := 0; i < n; i++ {
		raw, err := randomCode(8, backupCodeAlphabet)
		if err != nil {
			return nil, err
		}
		if _, err := q.ExecContext(ctx,
			"INSERT INTO mfa_backup_codes(code_hash, user_id) VALUES(?, ?)",
			sha256Hex(normalizeBackupCode(raw)), userID,
		); err != nil {
			return nil, err
		}
		out = append(out, raw[:4]+"-"+raw[4:])
	}
	return out, nil
}

// ConsumeBackupCode validates a code for a user and marks it used (single-use).
// Returns true on a successful redemption.
func (s *Store) ConsumeBackupCode(ctx context.Context, userID int, code string) bool {
	ok, _ := s.consumeBackupCode(ctx, userID, code)
	return ok
}

func (s *Store) VerifyLoginMFA(ctx context.Context, userID int, code string) (bool, error) {
	secret, _, err := s.GetTOTPSecret(ctx, userID)
	if err != nil {
		return false, err
	}
	if s.ValidateTOTPForUser(userID, secret, code) {
		return true, nil
	}
	return s.consumeBackupCode(ctx, userID, code)
}

func (s *Store) consumeBackupCode(ctx context.Context, userID int, code string) (bool, error) {
	hash := sha256Hex(normalizeBackupCode(code))
	res, err := s.db.ExecContext(ctx,
		"UPDATE mfa_backup_codes SET used_at = CURRENT_TIMESTAMP WHERE code_hash = ? AND user_id = ? AND used_at IS NULL",
		hash, userID,
	)
	if err != nil {
		return false, err
	}
	n, err := res.RowsAffected()
	return n > 0, err
}

// CountBackupCodes returns how many unused backup codes a user has left.
func (s *Store) CountBackupCodes(ctx context.Context, userID int) int {
	var n int
	_ = s.db.QueryRowContext(ctx, "SELECT COUNT(*) FROM mfa_backup_codes WHERE user_id = ? AND used_at IS NULL", userID).Scan(&n)
	return n
}

// randomFromAlphabet returns n characters drawn uniformly from alphabet using
// crypto/rand. Rejection sampling keeps the distribution unbiased.
func randomFromAlphabet(n int, alphabet string) (string, error) {
	out := make([]byte, n)
	size := len(alphabet)
	limit := 256 - (256 % size) // largest multiple of size that fits in a byte
	buf := make([]byte, 1)
	for i := 0; i < n; {
		if _, err := rand.Read(buf); err != nil {
			return "", err
		}
		if int(buf[0]) >= limit { // reject the biased tail
			continue
		}
		out[i] = alphabet[int(buf[0])%size]
		i++
	}
	return string(out), nil
}
