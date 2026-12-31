package auth

import (
	"context"
	"database/sql"
	"errors"
	"time"

	"github.com/lgldsilva/jackui/internal/dbutil"
)

type TokenPair struct {
	Access    string    `json:"access"`
	Refresh   string    `json:"refresh"`
	ExpiresAt time.Time `json:"expiresAt"`
	User      *User     `json:"user"`
}

type Rotation struct {
	Pair     TokenPair
	Remember bool
	Outcome  RefreshOutcome
}

type RefreshRequest struct {
	Token         string
	Grace         time.Duration
	UserAgent, IP string
}

func RefreshTTL(remember bool) time.Duration {
	if remember {
		return 30 * 24 * time.Hour
	}
	return 24 * time.Hour
}

var ErrInvalidMFA = errors.New("invalid MFA code")

type LoginSession struct {
	User *User
	Code string
	SessionOptions
}

// Only credential checks survive a disconnect. The request owns both writes.
func (s *Store) IssueLoginTokens(ctx, checks context.Context, tm *TokenManager, login LoginSession) (TokenPair, error) {
	user := login.User
	if !user.MfaEnabled {
		return s.IssueTokens(ctx, tm, user, login.SessionOptions)
	}
	secret, enabled, err := s.GetTOTPSecret(checks, user.ID)
	if err != nil {
		return TokenPair{}, err
	}
	if !enabled || login.Code == "" {
		return TokenPair{}, ErrInvalidMFA
	}
	if s.ValidateTOTPForUser(user.ID, secret, login.Code) {
		return s.IssueTokens(ctx, tm, user, login.SessionOptions)
	}
	// Count bad guesses even if the client disconnected. Only the conditional
	// update inside the transaction can authorize issuance.
	var unused bool
	err = s.db.QueryRowContext(checks, `SELECT EXISTS (SELECT 1 FROM mfa_backup_codes
        WHERE code_hash = ? AND user_id = ? AND used_at IS NULL)`,
		sha256Hex(normalizeBackupCode(login.Code)), user.ID).Scan(&unused)
	if err != nil {
		return TokenPair{}, err
	}
	if !unused {
		return TokenPair{}, ErrInvalidMFA
	}
	return s.issueWithBackup(ctx, tm, login)
}

func (s *Store) issueWithBackup(ctx context.Context, tm *TokenManager, login LoginSession) (TokenPair, error) {
	var pair TokenPair
	err := s.withUserLocked(ctx, login.User.ID, func(q dbQuerier) error {
		ok, err := consumeBackupCode(ctx, q, login.User.ID, login.Code)
		if err != nil {
			return err
		}
		if !ok {
			return ErrInvalidMFA
		}
		pair, err = login.issue(ctx, q, tm, login.User)
		return err
	})
	if err != nil {
		return TokenPair{}, err
	}
	return pair, nil
}

func (s *Store) IssueTokens(ctx context.Context, tm *TokenManager, user *User, opts SessionOptions) (TokenPair, error) {
	return opts.issue(ctx, s.db, tm, user)
}

func (opts SessionOptions) issue(ctx context.Context, q dbQuerier, tm *TokenManager, user *User) (TokenPair, error) {
	access, expires, err := tm.SignAccess(user)
	if err != nil {
		return TokenPair{}, err
	}
	refresh, err := insertRefreshToken(ctx, q, user.ID, opts)
	if err != nil {
		return TokenPair{}, err
	}
	return TokenPair{Access: access, ExpiresAt: expires, Refresh: refresh, User: user}, nil
}

func (s *Store) RotateRefreshToken(ctx context.Context, req RefreshRequest, tm *TokenManager) (Rotation, error) {
	result, err := s.rotate(ctx, req, tm)
	if !dbutil.IsReadOnlyErr(err) {
		return result, err
	}

	// A standby can only reissue access. Never advance the grace window there.
	result, err = req.lookup(ctx, s.db, false)
	if err != nil || !result.canIssue() {
		return result, err
	}
	result.Pair.Access, result.Pair.ExpiresAt, err = tm.SignAccess(result.Pair.User)
	if err != nil {
		return Rotation{}, err
	}
	result.Pair.Refresh = req.Token
	return result, nil
}

func (s *Store) rotate(ctx context.Context, req RefreshRequest, tm *TokenManager) (Rotation, error) {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return Rotation{}, err
	}
	defer func() { _ = tx.Rollback() }()
	result, err := req.lookup(ctx, tx, true)
	if err != nil || result.Outcome == RefreshInvalid {
		return result, err
	}
	if result.canIssue() {
		result.Pair, err = result.replace(ctx, tx, req, tm)
	} else {
		err = revokeAllSessions(ctx, tx, result.Pair.User.ID)
	}
	if err != nil {
		return Rotation{}, err
	}
	if err := tx.Commit(); err != nil {
		return Rotation{}, err
	}
	return result, nil
}

func (r Rotation) canIssue() bool {
	return (r.Outcome == RefreshRotated || r.Outcome == RefreshGraceReissue) && r.Pair.User.Active()
}

func (r Rotation) replace(ctx context.Context, q dbQuerier, req RefreshRequest, tm *TokenManager) (TokenPair, error) {
	if r.Outcome == RefreshRotated {
		res, err := q.ExecContext(ctx, "UPDATE refresh_tokens SET consumed_at = ? WHERE token_hash = ? AND consumed_at IS NULL",
			time.Now().UTC(), sha256Hex(req.Token))
		if err != nil {
			return TokenPair{}, err
		}
		if err := requireOneRow(res, errors.New("refresh token changed")); err != nil {
			return TokenPair{}, err
		}
	}
	opts := SessionOptions{Remember: r.Remember, UserAgent: req.UserAgent, IP: req.IP}
	return opts.issue(ctx, q, tm, r.Pair.User)
}

func (s *Store) PeekRefreshToken(ctx context.Context, plain string, grace time.Duration) (*User, bool, RefreshOutcome, error) {
	r, err := (RefreshRequest{Token: plain, Grace: grace}).lookup(ctx, s.db, false)
	return r.Pair.User, r.Remember, r.Outcome, err
}

func (req RefreshRequest) lookup(ctx context.Context, q dbQuerier, lock bool) (Rotation, error) {
	suffix := ""
	if lock {
		suffix = " FOR UPDATE"
	}
	hash := sha256Hex(req.Token)
	// Serialize with password resets and reuse revocations, then recheck the token.
	user, err := scanUserByID(q.QueryRowContext(ctx, userByIDQuery+"(SELECT user_id FROM refresh_tokens WHERE token_hash = ?)"+suffix, hash))
	if errors.Is(err, ErrUserNotFound) {
		return Rotation{}, nil
	}
	if err != nil {
		return Rotation{}, err
	}
	var remember int
	var expires time.Time
	var consumed sql.NullTime
	err = q.QueryRowContext(ctx,
		"SELECT expires_at, remember_me, consumed_at FROM refresh_tokens WHERE token_hash = ? AND user_id = ?"+suffix,
		hash, user.ID).Scan(&expires, &remember, &consumed)
	if errors.Is(err, sql.ErrNoRows) {
		return Rotation{}, nil
	}
	if err != nil {
		return Rotation{}, err
	}
	now := time.Now()
	if !now.Before(expires) {
		return Rotation{}, nil
	}
	outcome := RefreshRotated
	if consumed.Valid {
		outcome = RefreshReuse
		if now.Sub(consumed.Time) <= req.Grace {
			outcome = RefreshGraceReissue
		}
	}
	return Rotation{Pair: TokenPair{User: user}, Remember: remember == 1, Outcome: outcome}, nil
}
