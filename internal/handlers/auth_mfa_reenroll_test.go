package handlers

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/gin-gonic/gin"

	"github.com/lgldsilva/jackui/internal/auth"
)

const mfaTestPassword = "password1"

// callMFA runs a handler with the user's session and decodes its answer.
func callMFA(t *testing.T, h gin.HandlerFunc, user *auth.User, body string) (int, mfaAnswer) {
	t.Helper()
	w := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(w)
	c.Request = httptest.NewRequest(http.MethodPost, "/", strings.NewReader(body))
	c.Request.Header.Set("Content-Type", "application/json")
	c.Set("auth.claims", &auth.Claims{UserID: user.ID, Username: user.Username, Role: auth.RoleUser})
	h(c)
	var out mfaAnswer
	if err := json.Unmarshal(w.Body.Bytes(), &out); err != nil {
		t.Fatalf("body %s: %v", w.Body.String(), err)
	}
	return w.Code, out
}

type mfaAnswer struct {
	Secret      string   `json:"secret"`
	BackupCodes []string `json:"backupCodes"`
}

// codeBody is a verify body for secret, ahead steps from now (a step is
// accepted once per user, and one ahead is still inside the window).
func codeBody(secret string, ahead uint64) string {
	return `{"code":"` + totpCodeAt(secret, uint64(time.Now().Unix()/30)+ahead) + `"}`
}

// enrolMFA goes through both routes, as the account page does.
func enrolMFA(t *testing.T, store *auth.Store, user *auth.User, ahead uint64) mfaAnswer {
	t.Helper()
	status, started := callMFA(t, MFAEnrollStart(store), user, "")
	if status != http.StatusOK || started.Secret == "" {
		t.Fatalf("enrol: status = %d", status)
	}
	status, done := callMFA(t, MFAEnrollVerify(store), user, codeBody(started.Secret, ahead))
	if status != http.StatusOK || len(done.BackupCodes) != backupCodeCount {
		t.Fatalf("verify: status = %d, codes = %d", status, len(done.BackupCodes))
	}
	return mfaAnswer{Secret: started.Secret, BackupCodes: done.BackupCodes}
}

// assertMFA: the factor in force is exactly want, recovery codes included. It
// spends the codes.
func assertMFA(t *testing.T, store *auth.Store, userID int, want mfaAnswer) {
	t.Helper()
	ctx := context.Background()
	secret, enabled, err := store.GetTOTPSecret(ctx, userID)
	if err != nil || !enabled || secret != want.Secret {
		t.Errorf("enabled = %v, same secret = %v, err = %v", enabled, secret == want.Secret, err)
	}
	if n := store.CountBackupCodes(ctx, userID); n != len(want.BackupCodes) {
		t.Errorf("backup codes = %d, want %d", n, len(want.BackupCodes))
	}
	for _, code := range want.BackupCodes {
		if !store.ConsumeBackupCode(ctx, userID, code) {
			t.Errorf("a recovery code handed out on enrolment stopped working")
		}
	}
}

// A session alone must not remove the second factor: starting an enrolment used
// to overwrite the secret and switch MFA off, with no password and no code.
// Verifying again used to replace the recovery codes (that route is
// backup-codes/regenerate, which asks for the password).
func TestMFAEnroll_RefusedWhileEnabled(t *testing.T) {
	store := newAuthStore(t)
	user := createTestUser(t, store, "mfaon", mfaTestPassword)
	active := enrolMFA(t, store, user, 0)

	if status, got := callMFA(t, MFAEnrollStart(store), user, ""); status != http.StatusConflict || got.Secret != "" {
		t.Errorf("enrol: status = %d, new secret = %v; want 409 and none", status, got.Secret != "")
	}
	if status, got := callMFA(t, MFAEnrollVerify(store), user, codeBody(active.Secret, 1)); status != http.StatusConflict || len(got.BackupCodes) != 0 {
		t.Errorf("verify: status = %d, codes = %d; want 409 and none", status, len(got.BackupCodes))
	}
	assertMFA(t, store, user.ID, active)
}

// Changing authenticators stays possible: disable with the password, enrol
// again. An enrolment left unconfirmed can be restarted, and the last one wins.
func TestMFAEnroll_ReplaceAuthenticator(t *testing.T) {
	store := newAuthStore(t)
	user := createTestUser(t, store, "mfaswap", mfaTestPassword)
	old := enrolMFA(t, store, user, 0)

	if status, _ := callMFA(t, MFADisable(store), user, `{"password":"wrong"}`); status != http.StatusBadRequest {
		t.Fatalf("disable with a wrong password: status = %d", status)
	}
	if status, _ := callMFA(t, MFADisable(store), user, `{"password":"`+mfaTestPassword+`"}`); status != http.StatusOK {
		t.Fatalf("disable: status = %d", status)
	}
	_, abandoned := callMFA(t, MFAEnrollStart(store), user, "")
	fresh := enrolMFA(t, store, user, 1)

	if fresh.Secret == old.Secret || fresh.Secret == abandoned.Secret || abandoned.Secret == "" {
		t.Error("each enrolment must hand out its own secret")
	}
	if store.ConsumeBackupCode(context.Background(), user.ID, old.BackupCodes[0]) {
		t.Error("a recovery code of the disabled factor still works")
	}
	assertMFA(t, store, user.ID, fresh)
}

// Exactly one of a confirmation and a new enrolment running together wins, and
// the state is the winner's: a confirmed factor is never switched off by it.
func TestMFAEnroll_RaceWithConfirmation(t *testing.T) {
	store := newAuthStore(t)
	ctx := context.Background()
	user := createTestUser(t, store, "mfarace", mfaTestPassword)
	for range 25 {
		pendingTOTP(t, store, user.ID, "CONFIRMED")
		var codes []string
		var confirmErr, enrolErr error
		var wg sync.WaitGroup
		wg.Go(func() { codes, confirmErr = enableMFAWithBackupCodes(ctx, store, user.ID, "CONFIRMED") })
		wg.Go(func() { enrolErr = store.SetTOTPSecret(ctx, user.ID, "OTHER") })
		wg.Wait()

		switch {
		case confirmErr == nil && errors.Is(enrolErr, auth.ErrTOTPEnabled):
			assertMFA(t, store, user.ID, mfaAnswer{Secret: "CONFIRMED", BackupCodes: codes})
		case enrolErr == nil && errors.Is(confirmErr, auth.ErrTOTPSecretChanged):
			if secret, enabled, err := store.GetTOTPSecret(ctx, user.ID); err != nil || enabled || secret != "OTHER" {
				t.Fatalf("enrolment won: enabled = %v, secret = %q, err = %v", enabled, secret, err)
			}
		default:
			t.Fatalf("confirm err = %v, enrol err = %v; want exactly one winner", confirmErr, enrolErr)
		}
	}
}

// Two confirmations together: one wins, and the codes it handed out are the
// ones that work.
func TestMFAEnroll_RaceOfConfirmations(t *testing.T) {
	store := newAuthStore(t)
	user := createTestUser(t, store, "mfatwice", mfaTestPassword)
	for range 25 {
		pendingTOTP(t, store, user.ID, "CONFIRMED")
		var codes [2][]string
		var errs [2]error
		var wg sync.WaitGroup
		for i := range codes {
			wg.Go(func() {
				codes[i], errs[i] = enableMFAWithBackupCodes(context.Background(), store, user.ID, "CONFIRMED")
			})
		}
		wg.Wait()
		winner := 0
		if errs[0] != nil {
			winner = 1
		}
		if errs[winner] != nil || !errors.Is(errs[1-winner], auth.ErrTOTPSecretChanged) {
			t.Fatalf("errs = %v; want exactly one winner", errs)
		}
		assertMFA(t, store, user.ID, mfaAnswer{Secret: "CONFIRMED", BackupCodes: codes[winner]})
	}
}

func pendingTOTP(t *testing.T, store *auth.Store, userID int, secret string) {
	t.Helper()
	if err := store.DisableTOTP(context.Background(), userID); err != nil {
		t.Fatal(err)
	}
	if err := store.SetTOTPSecret(context.Background(), userID, secret); err != nil {
		t.Fatal(err)
	}
}
