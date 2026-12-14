package auth

import (
	"context"
	"database/sql"
	"encoding/base64"
	"encoding/json"
	"errors"
	"time"

	"github.com/go-webauthn/webauthn/webauthn"
)

// TokenInfo is the resolved payload of a consumed single-use token.
type TokenInfo struct {
	UserID  int    // 0 when the token isn't tied to a user (invites)
	Email   string // optional pre-set email (invites)
	Purpose string
}

// CreateToken issues a single-use token for a purpose (invite/verify/reset) and
// returns the PLAINTEXT (only its SHA-256 is stored). userID 0 → NULL row.
func (s *Store) CreateToken(ctx context.Context, purpose string, userID int, email string, ttl time.Duration) (string, error) {
	plain, err := randomToken(32)
	if err != nil {
		return "", err
	}
	var uid any
	if userID > 0 {
		uid = userID
	}
	_, err = s.db.ExecContext(ctx,
		`INSERT INTO auth_tokens(token_hash, user_id, purpose, email, expires_at) VALUES(?, ?, ?, ?, ?)`,
		sha256Hex(plain), uid, purpose, email, time.Now().Add(ttl).UTC(),
	)
	if err != nil {
		return "", err
	}
	return plain, nil
}

// CreateInvite issues an invite for a user or guest account. Admin accounts are
// never created from a link.
func (s *Store) CreateInvite(ctx context.Context, email string, role Role, ttl time.Duration) (string, error) {
	if role != RoleUser && role != RoleGuest {
		return "", errors.New("invites can only create user or guest accounts")
	}
	plain, err := randomToken(32)
	if err != nil {
		return "", err
	}
	_, err = s.db.ExecContext(ctx,
		`INSERT INTO auth_tokens(token_hash, purpose, email, expires_at, role) VALUES(?, ?, ?, ?, ?)`,
		sha256Hex(plain), TokenInvite, email, time.Now().Add(ttl).UTC(), string(role),
	)
	if err != nil {
		return "", err
	}
	return plain, nil
}

// ConsumeToken validates a token for the given purpose (exists, right purpose,
// not used, not expired) and marks it used (single-use). Returns its payload.
func (s *Store) ConsumeToken(ctx context.Context, plain, purpose string) (*TokenInfo, error) {
	return consumeToken(ctx, s.db, plain, purpose)
}

// dbQuerier is the subset of *sql.DB / *sql.Tx the shared helpers need, so the
// same statement runs standalone or inside a caller's transaction.
type dbQuerier interface {
	ExecContext(ctx context.Context, query string, args ...any) (sql.Result, error)
	QueryRowContext(ctx context.Context, query string, args ...any) *sql.Row
}

func consumeToken(ctx context.Context, q dbQuerier, plain, purpose string) (*TokenInfo, error) {
	hash := sha256Hex(plain)
	var uid sql.NullInt64
	var email string
	var exp time.Time
	var used sql.NullTime
	err := q.QueryRowContext(ctx,
		`SELECT user_id, email, expires_at, used_at FROM auth_tokens WHERE token_hash = ? AND purpose = ?`,
		hash, purpose,
	).Scan(&uid, &email, &exp, &used)
	if err == sql.ErrNoRows {
		return nil, errors.New("invalid token")
	}
	if err != nil {
		return nil, err
	}
	if used.Valid {
		return nil, errors.New("token already used")
	}
	if time.Now().After(exp) {
		return nil, errors.New("token expired")
	}
	// The redemption itself must be atomic: the `used_at IS NULL` predicate
	// makes this a single conditional UPDATE, so two concurrent consumers race
	// on one statement and only the winner's RowsAffected is 1 (the same
	// pattern as ConsumeBackupCode). A plain unconditional UPDATE here let both
	// racers succeed — the SELECTs above had both seen the row as unused.
	res, err := q.ExecContext(ctx,
		`UPDATE auth_tokens SET used_at = CURRENT_TIMESTAMP WHERE token_hash = ? AND used_at IS NULL`,
		hash,
	)
	if err != nil {
		return nil, err
	}
	if n, rerr := res.RowsAffected(); rerr != nil || n != 1 {
		return nil, errors.New("token already used")
	}
	ti := &TokenInfo{Email: email, Purpose: purpose}
	if uid.Valid {
		ti.UserID = int(uid.Int64)
	}
	return ti, nil
}

// ─── WebAuthn credentials ───────────────────────────────────────────────────

func credKey(id []byte) string { return base64.RawURLEncoding.EncodeToString(id) }

// AddCredential persists a newly-registered passkey for a user.
func (s *Store) AddCredential(ctx context.Context, userID int, cred *webauthn.Credential) error {
	blob, err := json.Marshal(cred)
	if err != nil {
		return err
	}
	_, err = s.db.ExecContext(ctx,
		`INSERT INTO webauthn_credentials(cred_id, user_id, data) VALUES(?, ?, ?)
		 ON CONFLICT(cred_id) DO UPDATE SET user_id = excluded.user_id, data = excluded.data`,
		credKey(cred.ID), userID, string(blob),
	)
	return err
}

// Credentials returns all passkeys registered by a user (empty slice if none).
func (s *Store) Credentials(ctx context.Context, userID int) ([]webauthn.Credential, error) {
	rows, err := s.db.QueryContext(ctx, "SELECT data FROM webauthn_credentials WHERE user_id = ?", userID)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	out := []webauthn.Credential{}
	for rows.Next() {
		var blob string
		if err := rows.Scan(&blob); err != nil {
			continue
		}
		var c webauthn.Credential
		if json.Unmarshal([]byte(blob), &c) == nil {
			out = append(out, c)
		}
	}
	return out, rows.Err()
}

// UpdateCredential rewrites a credential after a successful login (the sign
// counter advances and must be persisted to detect cloned authenticators).
func (s *Store) UpdateCredential(ctx context.Context, cred *webauthn.Credential) error {
	blob, err := json.Marshal(cred)
	if err != nil {
		return err
	}
	_, err = s.db.ExecContext(ctx, "UPDATE webauthn_credentials SET data = ? WHERE cred_id = ?", string(blob), credKey(cred.ID))
	return err
}

// HasPasskey reports whether a user has at least one registered passkey.
func (s *Store) HasPasskey(ctx context.Context, userID int) bool {
	var n int
	_ = s.db.QueryRowContext(ctx, "SELECT COUNT(*) FROM webauthn_credentials WHERE user_id = ?", userID).Scan(&n)
	return n > 0
}

// DeleteCredential removes one passkey (by base64url id) owned by a user.
func (s *Store) DeleteCredential(ctx context.Context, userID int, credIDB64 string) error {
	_, err := s.db.ExecContext(ctx, "DELETE FROM webauthn_credentials WHERE cred_id = ? AND user_id = ?", credIDB64, userID)
	return err
}
