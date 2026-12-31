// Package auth implements user authentication with JWT access tokens + opaque refresh tokens.
//
// Design:
//   - Access token: stateless JWT, short TTL (15min). Validated cryptographically per-request.
//   - Refresh token: opaque random string, long TTL (1 day normal, 30 days "remember me"),
//     stored hashed in DB so we can revoke (logout = delete row).
//   - Login returns both. Frontend hits /refresh when access expires to get a new pair (rolling refresh).
package auth

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"database/sql"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"time"
)

// ─── Refresh tokens ────────────────────────────────────────────────────────

type SessionOptions struct {
	TTL           time.Duration
	Remember      bool
	UserAgent, IP string
}

func (s *Store) CreateRefreshToken(ctx context.Context, userID int, opts SessionOptions) (string, error) {
	return insertRefreshToken(ctx, s.db, userID, opts)
}

func insertRefreshToken(ctx context.Context, q dbQuerier, userID int, opts SessionOptions) (string, error) {
	if opts.TTL == 0 {
		opts.TTL = RefreshTTL(opts.Remember)
	}
	plain, err := randomToken(32)
	if err != nil {
		return "", err
	}
	hash := sha256Hex(plain)
	rem := 0
	if opts.Remember {
		rem = 1
	}
	_, err = q.ExecContext(ctx,
		"INSERT INTO refresh_tokens(token_hash, user_id, expires_at, remember_me, user_agent, ip) VALUES(?, ?, ?, ?, ?, ?)",
		hash, userID, time.Now().Add(opts.TTL).UTC(), rem, opts.UserAgent, opts.IP,
	)
	if err != nil {
		return "", err
	}
	return plain, nil
}

// ValidateRefreshToken looks up a token, checks expiry, returns the owning user
// plus the `remember` flag that the session was created with.
func (s *Store) ValidateRefreshToken(ctx context.Context, plain string) (*User, bool, error) {
	hash := sha256Hex(plain)
	var userID int
	var exp time.Time
	var remember int
	err := s.db.QueryRowContext(ctx,
		"SELECT user_id, expires_at, remember_me FROM refresh_tokens WHERE token_hash = ?",
		hash,
	).Scan(&userID, &exp, &remember)
	if err == sql.ErrNoRows {
		return nil, false, errors.New("invalid refresh token")
	}
	if err != nil {
		return nil, false, err
	}
	if time.Now().UTC().After(exp) {
		return nil, false, errors.New("refresh token expired")
	}
	u, err := s.GetUserByID(ctx, userID)
	return u, remember == 1, err
}

// RefreshOutcome is the decision of a rotation attempt (RotateRefreshToken).
type RefreshOutcome int

const (
	RefreshInvalid      RefreshOutcome = iota // unknown or expired token
	RefreshRotated                            // we won the race; the token was consumed now
	RefreshGraceReissue                       // recently consumed by a concurrent refresh — reissue, don't revoke
	RefreshReuse                              // consumed long ago and presented again — treat as theft
)

// ConsumeRefreshToken deletes a refresh token (use on logout, or rolling rotation).
func (s *Store) ConsumeRefreshToken(ctx context.Context, plain string) error {
	hash := sha256Hex(plain)
	_, err := s.db.ExecContext(ctx, "DELETE FROM refresh_tokens WHERE token_hash = ?", hash)
	return err
}

// ConsumeRefreshTokenOnce atomically deletes a refresh token and reports whether
// THIS call was the one that removed it (RowsAffected == 1). Used by rotation to
// close the validate-then-delete TOCTOU: with two concurrent refreshes of the
// same token, only one gets `true` and may issue a new pair; the loser gets
// `false` (the token was already consumed) and must be rejected.
func (s *Store) ConsumeRefreshTokenOnce(ctx context.Context, plain string) (bool, error) {
	hash := sha256Hex(plain)
	res, err := s.db.ExecContext(ctx, "DELETE FROM refresh_tokens WHERE token_hash = ?", hash)
	if err != nil {
		return false, err
	}
	n, err := res.RowsAffected()
	return n == 1, err
}

// CleanupExpired removes refresh tokens past their TTL, plus soft-consumed tokens
// older than an hour (well past the rotation grace window) so they don't linger
// until their original TTL. Call periodically.
func (s *Store) CleanupExpired(ctx context.Context) error {
	now := time.Now().UTC()
	_, err := s.db.ExecContext(ctx,
		"DELETE FROM refresh_tokens WHERE expires_at < ? OR (consumed_at IS NOT NULL AND consumed_at < ?)",
		now, now.Add(-time.Hour),
	)
	return err
}

// ─── Session management ──────────────────────────────────────────────────────

// SessionInfo is one active refresh-token session, safe to show its owner. ID is
// the token_hash — exposing the HASH to the authenticated owner is harmless (it
// can't be used to authenticate, only to revoke that same session).
type SessionInfo struct {
	ID        string    `json:"id"`
	CreatedAt time.Time `json:"createdAt"`
	ExpiresAt time.Time `json:"expiresAt"`
	Remember  bool      `json:"remember"`
	Current   bool      `json:"current"`
	UserAgent string    `json:"userAgent"`
	IP        string    `json:"ip"`
}

// ListSessions returns a user's active sessions, newest first. currentPlain (the
// caller's own refresh token, may be empty) flags which row is "this device".
func (s *Store) ListSessions(ctx context.Context, userID int, currentPlain string) ([]SessionInfo, error) {
	rows, err := s.db.QueryContext(ctx,
		"SELECT token_hash, created_at, expires_at, remember_me, user_agent, ip FROM refresh_tokens WHERE user_id = ? AND consumed_at IS NULL ORDER BY created_at DESC",
		userID,
	)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	curHash := ""
	if currentPlain != "" {
		curHash = sha256Hex(currentPlain)
	}
	out := []SessionInfo{}
	for rows.Next() {
		var hash, ua, ip string
		var created, expires time.Time
		var remember int
		if err := rows.Scan(&hash, &created, &expires, &remember, &ua, &ip); err != nil {
			continue
		}
		out = append(out, SessionInfo{
			ID: hash, Remember: remember == 1, Current: hash == curHash,
			UserAgent: ua, IP: ip, CreatedAt: created, ExpiresAt: expires,
		})
	}
	return out, rows.Err()
}

// RevokeSession deletes one session by its id (token_hash), scoped to the owner
// so a user can't revoke another account's session.
func (s *Store) RevokeSession(ctx context.Context, userID int, id string) error {
	_, err := s.db.ExecContext(ctx, "DELETE FROM refresh_tokens WHERE token_hash = ? AND user_id = ?", id, userID)
	return err
}

// RevokeOtherSessions deletes every session for a user EXCEPT the caller's own
// (identified by currentPlain). Returns how many were dropped.
func (s *Store) RevokeOtherSessions(ctx context.Context, userID int, currentPlain string) (int, error) {
	var n int64
	err := s.withUserLocked(ctx, userID, func(q dbQuerier) error {
		res, err := q.ExecContext(ctx, "DELETE FROM refresh_tokens WHERE user_id = ? AND token_hash != ?", userID, sha256Hex(currentPlain))
		if err != nil {
			return err
		}
		n, err = res.RowsAffected()
		return err
	})
	return int(n), err
}

// RevokeAllSessions deletes every session for a user (used when an admin disables
// the account so existing logins can't keep refreshing).
func (s *Store) RevokeAllSessions(ctx context.Context, userID int) error {
	return s.withUserLocked(ctx, userID, func(q dbQuerier) error { return revokeAllSessions(ctx, q, userID) })
}

func (s *Store) withUserLocked(ctx context.Context, userID int, change func(dbQuerier) error) error {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()
	if err := lockUser(ctx, tx, userID); err != nil {
		return err
	}
	if err := change(tx); err != nil {
		return err
	}
	return tx.Commit()
}

// lockUser serializes every multi-session change of one account, in the order
// rotation uses: the user row first, then its sessions.
func lockUser(ctx context.Context, q dbQuerier, userID int) error {
	var id int
	err := q.QueryRowContext(ctx, "SELECT id FROM users WHERE id = ? FOR UPDATE", userID).Scan(&id)
	if errors.Is(err, sql.ErrNoRows) {
		return nil // nobody rotates the sessions of a deleted account
	}
	return err
}

func revokeAllSessions(ctx context.Context, q dbQuerier, userID int) error {
	_, err := q.ExecContext(ctx, "DELETE FROM refresh_tokens WHERE user_id = ?", userID)
	return err
}

// ─── helpers ───────────────────────────────────────────────────────────────

func randomToken(byteLen int) (string, error) {
	b := make([]byte, byteLen)
	if _, err := rand.Read(b); err != nil {
		return "", err
	}
	return base64.URLEncoding.WithPadding(base64.NoPadding).EncodeToString(b), nil
}

func sha256Hex(s string) string {
	h := sha256.Sum256([]byte(s))
	return hex.EncodeToString(h[:])
}
