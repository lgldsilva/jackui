package handlers

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/gin-gonic/gin"
	"github.com/lgldsilva/jackui/internal/auth"
)

// approvedDeviceCode starts a pairing and approves it for userID, returning the
// device code a TV would poll /device/token with.
func approvedDeviceCode(t *testing.T, flow *auth.DeviceFlow, userID int) string {
	t.Helper()
	deviceCode, p, err := flow.Start(auth.DeviceKeyMeta{DeviceID: "tv-77", Name: "TV", IP: "1.2.3.4"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := flow.Decide(p.UserCode, userID, true); err != nil {
		t.Fatal(err)
	}
	return deviceCode
}

func pollDeviceToken(t *testing.T, h gin.HandlerFunc, deviceCode string) (int, map[string]any, string) {
	t.Helper()
	gin.SetMode(gin.TestMode)
	r := gin.New()
	r.POST("/x", h)
	req := httptest.NewRequest(http.MethodPost, "/x", strings.NewReader(`{"deviceCode":"`+deviceCode+`"}`))
	req.Header.Set("Content-Type", "application/json")
	w := httptest.NewRecorder()
	r.ServeHTTP(w, req)
	return w.Code, decodeBody(t, w), w.Body.String()
}

// Regression (#380 follow-up): a transient failure loading the approver (the
// database restarting) used to answer 400 access_denied — a TERMINAL RFC 8628
// answer that tells the TV the user refused. It is a 503, with no internals,
// marked pairing_consumed (the code is spent: the TV must start over).
func TestDeviceToken_UserLoadDBDownIs503(t *testing.T) {
	flow := auth.NewDeviceFlow()
	code := approvedDeviceCode(t, flow, 1)
	status, body, raw := pollDeviceToken(t, DeviceToken(flow, closedAuthStore(t), testTM()), code)
	if status != http.StatusServiceUnavailable || body["code"] != codePairingConsumed {
		t.Fatalf("got %d %v, want 503 %s", status, body, codePairingConsumed)
	}
	if body["error"] == auth.DeviceErrDenied || strings.Contains(raw, "closed") || strings.Contains(raw, "sql") {
		t.Fatalf("transient failure leaked or looked like a denial: %s", raw)
	}
}

func TestDeviceToken_StatusByFailure(t *testing.T) {
	cases := []struct {
		name       string
		store      *fakeDeviceStore
		wantStatus int
		wantError  string
	}{
		{"approver deleted", &fakeDeviceStore{user: func(int) (*auth.User, error) { return nil, auth.ErrUserNotFound }}, http.StatusBadRequest, auth.DeviceErrDenied},
		{"approver disabled", &fakeDeviceStore{user: func(id int) (*auth.User, error) {
			return &auth.User{ID: id, Status: auth.StatusDisabled}, nil
		}}, http.StatusBadRequest, auth.DeviceErrDenied},
		{"approver load DB down", &fakeDeviceStore{user: func(int) (*auth.User, error) { return nil, errPGDown }}, http.StatusServiceUnavailable, deviceUnavailableMsg},
		{"key persist DB down", &fakeDeviceStore{create: func(int, auth.DeviceKeyMeta) (string, int64, error) { return "", 0, errPGDown }}, http.StatusServiceUnavailable, deviceUnavailableMsg},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			flow := auth.NewDeviceFlow()
			code := approvedDeviceCode(t, flow, 3)
			status, body, raw := pollDeviceToken(t, DeviceToken(flow, tc.store, testTM()), code)
			if status != tc.wantStatus || body["error"] != tc.wantError {
				t.Fatalf("got %d %v, want %d error=%q", status, body, tc.wantStatus, tc.wantError)
			}
			if strings.Contains(raw, "10.0.0.5") || strings.Contains(raw, "refused") {
				t.Fatalf("internal error leaked: %s", raw)
			}
		})
	}
}

func TestDeviceToken_FakeStoreHappyPath(t *testing.T) {
	flow := auth.NewDeviceFlow()
	code := approvedDeviceCode(t, flow, 3)
	store := &fakeDeviceStore{}
	status, body, _ := pollDeviceToken(t, DeviceToken(flow, store, testTM()), code)
	if status != http.StatusOK || body["deviceKey"] != "jkd_fake" || body["deviceId"] != "tv-77" {
		t.Fatalf("got %d %v", status, body)
	}
	if store.created.UserID != 3 || store.created.Meta.DeviceID != "tv-77" {
		t.Fatalf("key persisted for %+v", store.created)
	}
}

// Regression (#377 follow-up): a key revoked between LookupDeviceKey and the
// PIN charge reports ErrDeviceKeyInvalid; it must reach the TV as the
// definitive 401 invalid_device_key (drop the key), not a 503 or a 429.
func TestDeviceSession_KeyRevokedDuringPINCheckIs401(t *testing.T) {
	store := &fakeDeviceStore{pin: func(*auth.DeviceKey, string) error { return auth.ErrDeviceKeyInvalid }}
	w, body := serveDeviceRoute(t, http.MethodPost, DeviceSession(store, testTM()))
	if w.Code != http.StatusUnauthorized || body["code"] != codeInvalidDeviceKey {
		t.Fatalf("got %d %v, want 401 code=%s", w.Code, body, codeInvalidDeviceKey)
	}
	if _, ok := body["pinRequired"]; ok {
		t.Fatalf("a dead key must not ask for a PIN: %v", body)
	}
	if store.touched {
		t.Fatal("a refused session must not touch the key")
	}
}

// Device management 500s are generic: the database error is logged, not echoed.
func TestDeviceManagement_InternalErrorsDoNotLeak(t *testing.T) {
	store := closedAuthStore(t)
	claims := &auth.Claims{UserID: 1, Role: auth.RoleAdmin}
	cases := []struct {
		name string
		h    gin.HandlerFunc
		path string
		p    gin.Params
	}{
		{"list", ListDevices(store), "/api/auth/devices", nil},
		{"revoke", RevokeDevice(store), "/api/auth/devices/5", gin.Params{{Key: "id", Value: "5"}}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			gin.SetMode(gin.TestMode)
			w := httptest.NewRecorder()
			c, _ := gin.CreateTestContext(w)
			c.Request = httptest.NewRequest(http.MethodGet, tc.path, nil)
			c.Params = tc.p
			c.Set("auth.claims", claims)
			tc.h(c)
			if w.Code != http.StatusInternalServerError || !strings.Contains(w.Body.String(), `"error":"internal error"`) {
				t.Fatalf("got %d %s, want generic 500", w.Code, w.Body)
			}
		})
	}
}

// A caller that hung up gets a bodiless 499, not a logged 500.
func TestDeviceManagement_ClientGoneIs499(t *testing.T) {
	w := callGone(ListDevices(newAuthStore(t)), http.MethodGet, "/api/auth/devices", "", nil, &auth.Claims{UserID: 1})
	if w.Code != 499 || w.Body.Len() != 0 {
		t.Fatalf("got %d %q, want bodiless 499", w.Code, w.Body)
	}
}
