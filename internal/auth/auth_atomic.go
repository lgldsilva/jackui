package auth

import (
	"context"
	"errors"
	"fmt"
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
	token, err := consumeToken(ctx, tx, plain, TokenResetPassword)
	switch err {
	case errInvalidToken, errExpiredToken, errUsedToken:
		return ErrResetInvalid
	case nil:
		if token.UserID <= 0 {
			return ErrResetInvalid
		}
	default:
		return err
	}
	if err := setPasswordHash(ctx, tx, token.UserID, hash); err != nil {
		return err
	}
	if err := revokeAllSessions(ctx, tx, token.UserID); err != nil {
		return err
	}
	if err := revokeAllDeviceKeys(ctx, tx, token.UserID); err != nil {
		return err
	}
	return tx.Commit()
}
