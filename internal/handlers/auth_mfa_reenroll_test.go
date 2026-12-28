package handlers

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/gin-gonic/gin"

	"github.com/lgldsilva/jackui/internal/auth"
)

func callMFA(h gin.HandlerFunc, userID int, body string) *httptest.ResponseRecorder {
	w := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(w)
	c.Request = httptest.NewRequest(http.MethodPost, "/", strings.NewReader(body))
	c.Request.Header.Set("Content-Type", "application/json")
	setAuth(c, userID, false)
	h(c)
	return w
}

func enabledMFA(t *testing.T, store *auth.Store) (userID int, secret string) {
	t.Helper()
	user := createTestUser(t, store, "mfaon", "password1")
	secret, err := auth.GenerateTOTPSecret()
	if err != nil {
		t.Fatal(err)
	}
	if err := store.SetTOTPSecret(context.Background(), user.ID, secret); err != nil {
		t.Fatal(err)
	}
	if _, err := store.EnableTOTPWithBackupCodes(context.Background(), user.ID, secret, backupCodeCount); err != nil {
		t.Fatal(err)
	}
	return user.ID, secret
}

func assertMFAUntouched(t *testing.T, store *auth.Store, userID int, want string) {
	t.Helper()
	secret, enabled, err := store.GetTOTPSecret(context.Background(), userID)
	if err != nil || !enabled || secret != want {
		t.Errorf("enabled = %v, same secret = %v, err = %v; the active factor must stay", enabled, secret == want, err)
	}
	if n := store.CountBackupCodes(context.Background(), userID); n != backupCodeCount {
		t.Errorf("backup codes = %d, want %d", n, backupCodeCount)
	}
}

// A session alone must not remove the second factor: starting an enrolment used
// to overwrite the secret and switch MFA off, with no password and no code.
func TestMFAEnrollStart_RefusedWhileEnabled(t *testing.T) {
	store := newAuthStore(t)
	userID, secret := enabledMFA(t, store)

	w := callMFA(MFAEnrollStart(store), userID, "")

	if w.Code != http.StatusConflict || strings.Contains(w.Body.String(), "otpauth") {
		t.Errorf("status = %d, body = %s; want 409 and no new secret", w.Code, w.Body.String())
	}
	assertMFAUntouched(t, store, userID, secret)
}

// Verifying again must not replace the recovery codes: that route is
// backup-codes/regenerate, which asks for the password.
func TestMFAEnrollVerify_RefusedWhileEnabled(t *testing.T) {
	store := newAuthStore(t)
	userID, secret := enabledMFA(t, store)
	code := totpCodeAt(secret, uint64(time.Now().Unix()/30))

	w := callMFA(MFAEnrollVerify(store), userID, `{"code":"`+code+`"}`)

	if w.Code != http.StatusConflict || strings.Contains(w.Body.String(), "backupCodes") {
		t.Errorf("status = %d, body = %s; want 409 and no codes", w.Code, w.Body.String())
	}
	assertMFAUntouched(t, store, userID, secret)
}

// Replacing the authenticator stays possible: disable (password), enrol again.
// An enrolment left unconfirmed can be restarted too.
func TestMFAEnrollStart_AllowedWhileNotEnabled(t *testing.T) {
	store := newAuthStore(t)
	userID, _ := enabledMFA(t, store)
	if err := store.DisableTOTP(context.Background(), userID); err != nil {
		t.Fatal(err)
	}
	for range 2 {
		if w := callMFA(MFAEnrollStart(store), userID, ""); w.Code != http.StatusOK || !strings.Contains(w.Body.String(), "otpauth") {
			t.Fatalf("status = %d, body = %s", w.Code, w.Body.String())
		}
	}
}

// An enrolment racing the confirmation may win or lose, but never leaves MFA
// enabled with a secret other than the one that was confirmed.
func TestMFAEnroll_RaceKeepsConfirmedSecret(t *testing.T) {
	store := newAuthStore(t)
	ctx := context.Background()
	user := createTestUser(t, store, "mfarace", "password1")
	for range 25 {
		if err := store.DisableTOTP(ctx, user.ID); err != nil {
			t.Fatal(err)
		}
		if err := store.SetTOTPSecret(ctx, user.ID, "CONFIRMED"); err != nil {
			t.Fatal(err)
		}
		var wg sync.WaitGroup
		wg.Go(func() { _, _ = enableMFAWithBackupCodes(ctx, store, user.ID, "CONFIRMED") })
		wg.Go(func() { _ = store.SetTOTPSecret(ctx, user.ID, "OTHER") })
		wg.Wait()
		if secret, enabled, err := store.GetTOTPSecret(ctx, user.ID); err != nil || (enabled && secret != "CONFIRMED") {
			t.Fatalf("enabled = %v with secret %q, err = %v", enabled, secret, err)
		}
	}
}
