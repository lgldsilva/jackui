package auth

import (
	"context"
	"errors"
	"testing"
	"time"
)

type loginFixture struct {
	store  *Store
	tm     *TokenManager
	user   *User
	secret string
	backup []string
}

func newLoginFixture(t *testing.T, mfa bool) loginFixture {
	t.Helper()
	f := loginFixture{store: newTestStore(t), tm: NewTokenManager(make([]byte, 32), time.Minute)}
	id, err := f.store.CreateUser(t.Context(), "bob", "pass", RoleUser)
	if err != nil {
		t.Fatal(err)
	}
	if mfa {
		if f.secret, err = GenerateTOTPSecret(); err != nil {
			t.Fatal(err)
		}
		if err := f.store.SetTOTPSecret(t.Context(), id, f.secret); err != nil {
			t.Fatal(err)
		}
		if f.backup, err = f.store.EnableTOTPWithBackupCodes(t.Context(), id, f.secret, 2); err != nil {
			t.Fatal(err)
		}
	}
	if f.user, err = f.store.GetUserByID(t.Context(), id); err != nil {
		t.Fatal(err)
	}
	return f
}

func (f loginFixture) login(ctx, checks context.Context, code string) (TokenPair, error) {
	return f.store.IssueLoginTokens(ctx, checks, f.tm, LoginSession{User: f.user, Code: code, SessionOptions: SessionOptions{Remember: true}})
}

func (f loginFixture) sessions(t *testing.T) int {
	t.Helper()
	list, err := f.store.ListSessions(t.Context(), f.user.ID, "")
	if err != nil {
		t.Fatal(err)
	}
	return len(list)
}

func (f loginFixture) totp() string {
	return totpAt(f.secret, uint64(time.Now().Unix()/int64(totpStep.Seconds())))
}

func TestIssueLoginTokens(t *testing.T) {
	for _, tc := range []struct {
		name string
		mfa  bool
		code func(loginFixture) string
		want error
	}{
		{"password alone when the account has no MFA", false, func(loginFixture) string { return "" }, nil},
		{"authenticator code", true, loginFixture.totp, nil},
		{"backup code", true, func(f loginFixture) string { return f.backup[0] }, nil},
		{"missing code", true, func(loginFixture) string { return "" }, ErrInvalidMFA},
		{"wrong code", true, func(loginFixture) string { return "not-a-code" }, ErrInvalidMFA},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := newLoginFixture(t, tc.mfa)
			pair, err := f.login(t.Context(), t.Context(), tc.code(f))
			if !errors.Is(err, tc.want) {
				t.Fatalf("err = %v, want %v", err, tc.want)
			}
			if tc.want != nil {
				if pair.Access != "" || pair.Refresh != "" || f.sessions(t) != 0 {
					t.Fatal("a refused login must not open a session")
				}
				return
			}
			claims, err := f.tm.ParseAccess(pair.Access)
			if err != nil || claims.UserID != f.user.ID || pair.User != f.user || !pair.ExpiresAt.After(time.Now()) {
				t.Fatalf("access token does not belong to the user: %+v, %v", claims, err)
			}
			user, remember, err := f.store.ValidateRefreshToken(t.Context(), pair.Refresh)
			if err != nil || user.ID != f.user.ID || !remember {
				t.Fatalf("refresh token is not usable: %v, remember %v", err, remember)
			}
		})
	}
}

func TestIssueLoginTokens_BackupCodeWorksOnce(t *testing.T) {
	f := newLoginFixture(t, true)
	if _, err := f.login(t.Context(), t.Context(), f.backup[0]); err != nil {
		t.Fatal(err)
	}
	if _, err := f.login(t.Context(), t.Context(), f.backup[0]); !errors.Is(err, ErrInvalidMFA) {
		t.Fatalf("replay = %v, want ErrInvalidMFA", err)
	}
	if n := f.store.CountBackupCodes(t.Context(), f.user.ID); n != 1 || f.sessions(t) != 1 {
		t.Fatalf("codes left = %d, sessions = %d, want 1 and 1", n, f.sessions(t))
	}
}

// The client gave up after the code was checked: nothing may be spent.
func TestIssueLoginTokens_DisconnectKeepsTheBackupCode(t *testing.T) {
	f := newLoginFixture(t, true)
	gone, cancel := context.WithCancel(t.Context())
	cancel()
	if _, err := f.login(gone, t.Context(), f.backup[0]); !errors.Is(err, context.Canceled) {
		t.Fatalf("err = %v, want context.Canceled", err)
	}
	if n := f.store.CountBackupCodes(t.Context(), f.user.ID); n != 2 || f.sessions(t) != 0 {
		t.Fatalf("codes left = %d, sessions = %d, want 2 and 0", n, f.sessions(t))
	}
	if _, err := f.login(t.Context(), t.Context(), f.backup[0]); err != nil {
		t.Fatalf("the code must still work: %v", err)
	}
}

// A database failure is never reported as a wrong code or an invalid session.
func TestLoginStoreFailuresAreNotRefusals(t *testing.T) {
	f := newLoginFixture(t, true)
	token, err := f.store.CreateRefreshToken(t.Context(), f.user.ID, SessionOptions{})
	if err != nil {
		t.Fatal(err)
	}
	if err := f.store.db.Close(); err != nil {
		t.Fatal(err)
	}
	if _, err := f.login(t.Context(), t.Context(), f.backup[0]); err == nil || errors.Is(err, ErrInvalidMFA) {
		t.Errorf("login = %v, want a store failure", err)
	}
	if _, err := f.store.RotateRefreshToken(t.Context(), RefreshRequest{Token: token}, f.tm); err == nil {
		t.Error("rotation must report the failure")
	}
	if _, _, _, err := f.store.PeekRefreshToken(t.Context(), token, 0); err == nil {
		t.Error("peek must report the failure")
	}
	if err := f.store.ResetPassword(t.Context(), "any", "new-password"); err == nil || errors.Is(err, ErrResetInvalid) {
		t.Errorf("reset = %v, want a store failure", err)
	}
}

// On a read-only standby the session goes on with the same refresh token.
func TestRotateRefreshToken_ReadOnlyReissuesAccess(t *testing.T) {
	f := newLoginFixture(t, false)
	token, err := f.store.CreateRefreshToken(t.Context(), f.user.ID, SessionOptions{Remember: true})
	if err != nil {
		t.Fatal(err)
	}
	f.store.db.SetMaxOpenConns(1)
	if _, err := f.store.db.ExecContext(t.Context(), "SET default_transaction_read_only = on"); err != nil {
		t.Fatal(err)
	}
	got, err := f.store.RotateRefreshToken(t.Context(), RefreshRequest{Token: token, Grace: time.Minute}, f.tm)
	if err != nil || got.Pair.Access == "" || got.Pair.Refresh != token || !got.Remember {
		t.Fatalf("read-only rotation = %+v, %v", got, err)
	}
	if got, err := f.store.RotateRefreshToken(t.Context(), RefreshRequest{Token: "unknown"}, f.tm); err != nil || got.Outcome != RefreshInvalid || got.Pair.Access != "" {
		t.Fatalf("unknown token = %+v, %v", got, err)
	}
	if _, err := f.store.db.ExecContext(t.Context(), "SET default_transaction_read_only = off"); err != nil {
		t.Fatal(err)
	}
	user, remember, outcome, err := f.store.PeekRefreshToken(t.Context(), token, time.Minute)
	if err != nil || outcome != RefreshRotated || !remember || user.ID != f.user.ID {
		t.Fatalf("the token must not have been spent: %v, %v", outcome, err)
	}
}

func TestResetPassword(t *testing.T) {
	f := newLoginFixture(t, false)
	if _, err := f.store.CreateRefreshToken(t.Context(), f.user.ID, SessionOptions{}); err != nil {
		t.Fatal(err)
	}
	link, err := f.store.CreateToken(t.Context(), TokenResetPassword, f.user.ID, "", time.Hour)
	if err != nil {
		t.Fatal(err)
	}
	expired, err := f.store.CreateToken(t.Context(), TokenResetPassword, f.user.ID, "", -time.Hour)
	if err != nil {
		t.Fatal(err)
	}
	for name, token := range map[string]string{"unknown": "nope", "expired": expired} {
		if err := f.store.ResetPassword(t.Context(), token, "new-password"); !errors.Is(err, ErrResetInvalid) {
			t.Errorf("%s link = %v, want ErrResetInvalid", name, err)
		}
	}
	if _, err := f.store.VerifyPassword(t.Context(), "bob", "pass"); err != nil {
		t.Fatalf("a refused link changed the password: %v", err)
	}
	if err := f.store.ResetPassword(t.Context(), link, "new-password"); err != nil {
		t.Fatal(err)
	}
	if _, err := f.store.VerifyPassword(t.Context(), "bob", "new-password"); err != nil {
		t.Fatal(err)
	}
	if _, err := f.store.VerifyPassword(t.Context(), "bob", "pass"); !errors.Is(err, ErrInvalidCredentials) {
		t.Errorf("old password = %v, want ErrInvalidCredentials", err)
	}
	if n := f.sessions(t); n != 0 {
		t.Errorf("sessions left = %d, want 0", n)
	}
	if err := f.store.ResetPassword(t.Context(), link, "another"); !errors.Is(err, ErrResetInvalid) {
		t.Errorf("second use = %v, want ErrResetInvalid", err)
	}
}

func TestOAuthPendingClaim(t *testing.T) {
	flow := NewOAuthFlowStore()
	code, err := flow.SavePending(7, true)
	if err != nil {
		t.Fatal(err)
	}
	if id, remember, ok := flow.ClaimPending(code); !ok || id != 7 || !remember {
		t.Fatalf("claim = %d, %v, %v", id, remember, ok)
	}
	if _, _, ok := flow.ClaimPending(code); ok {
		t.Fatal("two exchanges must not run with the same code")
	}
	flow.ReleasePending(code)
	if _, _, ok := flow.ClaimPending(code); !ok {
		t.Fatal("a released code must be usable again")
	}
	flow.ReleasePending("unknown")
	flow.ConsumePending(code)
	flow.ReleasePending(code)
	if _, _, ok := flow.ClaimPending(code); ok {
		t.Fatal("a spent code must not come back")
	}
}
