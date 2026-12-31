package auth

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"time"
)

// ErrInviteInvalid is returned when an invite token cannot be redeemed.
var ErrInviteInvalid = errors.New("invalid or expired invite")

// VerifyEmailWithToken spends an email-verification token and marks the
// address verified in one transaction: either both happen or the token stays
// usable. Validation (existence, purpose, expiry, single use) is unchanged and
// fails closed.
func (s *Store) VerifyEmailWithToken(ctx context.Context, plain string) error {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()
	ti, err := consumeToken(ctx, tx, plain, TokenVerifyEmail)
	if err != nil {
		return err
	}
	if err := setEmailVerified(ctx, tx, ti.UserID, ""); err != nil {
		return err
	}
	return tx.Commit()
}

// CreateUserWithInvite redeems an invite and creates the (active) account in
// one transaction, so a failed insert never burns the invite. An invite that
// cannot be redeemed yields ErrInviteInvalid.
func (s *Store) CreateUserWithInvite(ctx context.Context, invite, username, email, password string, role Role) (int, error) {
	hash, err := hashCredential(ctx, password)
	if err != nil {
		return 0, fmt.Errorf(errHashPassword, err)
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return 0, err
	}
	defer func() { _ = tx.Rollback() }()
	if _, err := consumeToken(ctx, tx, invite, TokenInvite); err != nil {
		return 0, ErrInviteInvalid
	}
	// The invite's profile can only narrow the caller's default (a guest
	// invite makes a guest); it never widens it.
	var invited string
	if err := tx.QueryRowContext(ctx, `SELECT role FROM auth_tokens WHERE token_hash = ?`, sha256Hex(invite)).Scan(&invited); err != nil {
		return 0, err
	}
	if Role(invited) == RoleGuest {
		role = RoleGuest
	}
	id, err := insertUserFull(ctx, tx, username, email, string(hash), role, StatusActive)
	if err != nil {
		return 0, err
	}
	return id, tx.Commit()
}

var ErrResetInvalid = errors.New("invalid or expired reset token")

func (s *Store) ResetPassword(ctx context.Context, plain, password string) error {
	// Hash before taking locks or spending the link.
	hash, err := hashCredential(ctx, password)
	if err != nil {
		return err
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()
	userID, err := consumeResetToken(ctx, tx, plain)
	if err != nil {
		return err
	}
	if err := setPasswordHash(ctx, tx, userID, hash); err != nil {
		return err
	}
	if err := revokeAllSessions(ctx, tx, userID); err != nil {
		return err
	}
	if err := revokeAllDeviceKeys(ctx, tx, userID); err != nil {
		return err
	}
	return tx.Commit()
}

// Account deletion cascades to auth_tokens. Take the same lock order, then
// check every condition again at redemption, including expiry after the wait.
func consumeResetToken(ctx context.Context, tx dbQuerier, plain string) (int, error) {
	hash := sha256Hex(plain)
	var userID int
	err := tx.QueryRowContext(ctx, `SELECT id FROM users WHERE id > 0 AND id =
        (SELECT user_id FROM auth_tokens WHERE token_hash = ? AND purpose = ?) FOR UPDATE`,
		hash, TokenResetPassword).Scan(&userID)
	if errors.Is(err, sql.ErrNoRows) {
		return 0, ErrResetInvalid
	}
	if err != nil {
		return 0, err
	}
	res, err := tx.ExecContext(ctx, `UPDATE auth_tokens SET used_at = CURRENT_TIMESTAMP
        WHERE token_hash = ? AND purpose = ? AND user_id = ? AND used_at IS NULL AND expires_at > ?`,
		hash, TokenResetPassword, userID, time.Now().UTC())
	if err != nil {
		return 0, err
	}
	return userID, requireOneRow(res, ErrResetInvalid)
}
