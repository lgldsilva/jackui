package handlers

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/lgldsilva/jackui/internal/auth"
	"github.com/lgldsilva/jackui/internal/handlers/httpshared"
)

// These tests pin the inactive-account contract of POST /api/auth/media-token
// (SEC-1): a disabled or pending account must be refused exactly like the
// refresh path — 403 "account inactive" with a "status" field, no token, and
// every refresh session revoked. The active-user path is already covered by
// TestMediaToken_Success (auth_more_test.go).

// seedTwoSessions plants two refresh sessions for the user and returns the
// plain value of the first (the one later presented). The second, never
// presented token is what makes the post-revoke "sessions == 0" assertion
// non-vacuous on the refresh path, where the presented token is consumed
// before the inactive branch runs.
func seedTwoSessions(t *testing.T, store *auth.Store, user *auth.User) string {
	t.Helper()
	plain, err := store.CreateRefreshToken(context.Background(), user.ID, auth.SessionOptions{TTL: time.Hour})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := store.CreateRefreshToken(context.Background(), user.ID, auth.SessionOptions{TTL: time.Hour, UserAgent: "other"}); err != nil {
		t.Fatal(err)
	}
	return plain
}

// assertInactiveBody checks the shared 403 body: error, status field and the
// status-derived code — the same shape the refresh path writes today.
func assertInactiveBody(t *testing.T, w *httptest.ResponseRecorder, wantStatus auth.Status) {
	t.Helper()
	if w.Code != http.StatusForbidden {
		t.Errorf("status = %d, want 403; body: %s", w.Code, w.Body.String())
	}
	var body map[string]any
	_ = json.Unmarshal(w.Body.Bytes(), &body)
	if body["error"] != "account inactive" {
		t.Errorf("error = %v, want %q", body["error"], "account inactive")
	}
	if body["status"] != string(wantStatus) {
		t.Errorf("status field = %v, want %q", body["status"], wantStatus)
	}
	if body["code"] != httpshared.ErrorCodeForStatus(http.StatusForbidden) {
		t.Errorf("code = %v, want %q", body["code"], httpshared.ErrorCodeForStatus(http.StatusForbidden))
	}
}

// A disabled account with a still-valid access token must not mint a media
// token: 403 with the refresh body and every refresh session revoked.
func TestMediaToken_DisabledUser(t *testing.T) {
	gin.SetMode(gin.TestMode)
	store := newAuthStore(t)
	user := createTestUser(t, store, "mediadisabled", "pass")
	tm := auth.NewTokenManager([]byte("test-secret-key-32-bytes-long!!"), 15*time.Minute)
	seedTwoSessions(t, store, user)
	if err := store.SetStatus(context.Background(), user.ID, auth.StatusDisabled); err != nil {
		t.Fatal(err)
	}
	assertSessionCount(t, store, user.ID, 2)

	w := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(w)
	c.Request = httptest.NewRequest(http.MethodPost, "/api/auth/media-token", nil)
	setAuth(c, user.ID, false)
	MediaToken(store, tm)(c)

	assertInactiveBody(t, w, auth.StatusDisabled)
	var body map[string]any
	_ = json.Unmarshal(w.Body.Bytes(), &body)
	if _, ok := body["token"]; ok {
		t.Error("body must not carry a token")
	}
	assertSessionCount(t, store, user.ID, 0)
}

// A pending (awaiting approval) account is refused the same way.
func TestMediaToken_PendingUser(t *testing.T) {
	gin.SetMode(gin.TestMode)
	store := newAuthStore(t)
	user := createTestUser(t, store, "mediapending", "pass")
	tm := auth.NewTokenManager([]byte("test-secret-key-32-bytes-long!!"), 15*time.Minute)
	seedTwoSessions(t, store, user)
	if err := store.SetStatus(context.Background(), user.ID, auth.StatusPending); err != nil {
		t.Fatal(err)
	}
	assertSessionCount(t, store, user.ID, 2)

	w := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(w)
	c.Request = httptest.NewRequest(http.MethodPost, "/api/auth/media-token", nil)
	setAuth(c, user.ID, false)
	MediaToken(store, tm)(c)

	assertInactiveBody(t, w, auth.StatusPending)
	var body map[string]any
	_ = json.Unmarshal(w.Body.Bytes(), &body)
	if _, ok := body["token"]; ok {
		t.Error("body must not carry a token")
	}
	assertSessionCount(t, store, user.ID, 0)
}

// Characterisation: an empty status is treated as active — defensive parity
// with the refresh clause (status is NOT NULL DEFAULT 'active' since
// 0002_init, so new rows never hit this).
func TestMediaToken_EmptyStatusTreatedAsActive(t *testing.T) {
	gin.SetMode(gin.TestMode)
	store := newAuthStore(t)
	id, err := store.CreateUserFull(context.Background(), "legacy", "legacy@test.com", "pass", auth.RoleUser, auth.Status(""))
	if err != nil {
		t.Fatal(err)
	}
	user, err := store.GetUserByID(context.Background(), id)
	if err != nil {
		t.Fatal(err)
	}
	tm := auth.NewTokenManager([]byte("test-secret-key-32-bytes-long!!"), 15*time.Minute)

	w := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(w)
	c.Request = httptest.NewRequest(http.MethodPost, "/api/auth/media-token", nil)
	setAuth(c, user.ID, false)
	MediaToken(store, tm)(c)

	if w.Code != http.StatusOK {
		t.Errorf("status = %d, want 200; body: %s", w.Code, w.Body.String())
	}
	var body map[string]any
	_ = json.Unmarshal(w.Body.Bytes(), &body)
	if body["token"] == nil || body["token"] == "" {
		t.Error("expected non-empty token")
	}
}

// The revocation must run detached: a client that already dropped still gets
// the 403 and loses both sessions (without the detached ctx the lookup fails
// on the cancelled request and both tokens survive).
func TestMediaToken_DisabledUserClientGone(t *testing.T) {
	store := newAuthStore(t)
	user := createTestUser(t, store, "mediagone", "pass")
	tm := auth.NewTokenManager([]byte("test-secret-key-32-bytes-long!!"), 15*time.Minute)
	seedTwoSessions(t, store, user)
	if err := store.SetStatus(context.Background(), user.ID, auth.StatusDisabled); err != nil {
		t.Fatal(err)
	}
	assertSessionCount(t, store, user.ID, 2)

	claims := &auth.Claims{UserID: user.ID, Username: user.Username, Role: auth.RoleUser}
	w := callGone(MediaToken(store, tm), http.MethodPost, "/api/auth/media-token", "", nil, claims)

	if w.Code != http.StatusForbidden {
		t.Errorf("status = %d, want 403; body: %s", w.Code, w.Body.String())
	}
	assertSessionCount(t, store, user.ID, 0)
}

// The amr=device branch (SignDeviceMedia) must not bypass the check. A device
// session cannot be minted for a non-active user (DeviceToken refuses), so the
// user is paired while active and disabled right after.
func TestDeviceMediaToken_DisabledUser(t *testing.T) {
	e := newDeviceMediaEnv(t)
	carol := e.mkUser(t, "carol", auth.RoleUser)
	sess := e.pair(t, carol, "tv-off")
	if err := e.store.SetStatus(context.Background(), carol.ID, auth.StatusDisabled); err != nil {
		t.Fatal(err)
	}

	w, body := e.do(http.MethodPost, "/api/auth/media-token", "Bearer "+sess["access"].(string), nil)

	assertInactiveBody(t, w, auth.StatusDisabled)
	if _, ok := body["token"]; ok {
		t.Error("body must not carry a token")
	}
}

// Characterisation of the refresh path's inactive branch — the contract the
// media path now shares. Must pass before AND after the refactor.
func TestRefresh_InactiveAccountBody(t *testing.T) {
	gin.SetMode(gin.TestMode)
	store := newAuthStore(t)
	user := createTestUser(t, store, "refreshbody", "pass")
	tm := auth.NewTokenManager([]byte("test-secret-key-32-bytes-long!!"), 15*time.Minute)
	plain := seedTwoSessions(t, store, user)
	if err := store.SetStatus(context.Background(), user.ID, auth.StatusDisabled); err != nil {
		t.Fatal(err)
	}
	assertSessionCount(t, store, user.ID, 2)

	w := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(w)
	body, _ := json.Marshal(map[string]string{"refresh": plain})
	c.Request = httptest.NewRequest(http.MethodPost, "/api/auth/refresh", bytes.NewReader(body))
	c.Request.Header.Set("Content-Type", "application/json")

	Refresh(store, tm)(c)

	assertInactiveBody(t, w, auth.StatusDisabled)
	assertSessionCount(t, store, user.ID, 0)
}
