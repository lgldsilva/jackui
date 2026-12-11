package handlers

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/lgldsilva/jackui/internal/auth"
)

// fakeDeviceStore lets the device-key handlers see transient store failures
// (a Postgres restart) without a database; nil funcs succeed.
type fakeDeviceStore struct {
	lookup   func(string) (*auth.DeviceKey, error)
	pin      func(*auth.DeviceKey, string) error
	user     func(int) (*auth.User, error)
	profiles func(int64) ([]auth.DeviceKey, error)
	use      func(int64) (auth.Status, auth.Role, error)
	create   func(int, auth.DeviceKeyMeta) (string, int64, error)
	touched  bool
	created  struct {
		UserID int
		Meta   auth.DeviceKeyMeta
	}
}

func (f *fakeDeviceStore) CreateDeviceKey(_ context.Context, userID int, meta auth.DeviceKeyMeta) (string, int64, error) {
	f.created.UserID, f.created.Meta = userID, meta
	if f.create != nil {
		return f.create(userID, meta)
	}
	return auth.DeviceKeyPrefix + "fake", 9, nil
}

func (f *fakeDeviceStore) LookupDeviceKey(_ context.Context, plain string) (*auth.DeviceKey, error) {
	if f.lookup != nil {
		return f.lookup(plain)
	}
	return &auth.DeviceKey{ID: 7, UserID: 3, DeviceID: "tv-1"}, nil
}

func (f *fakeDeviceStore) CheckDevicePIN(_ context.Context, k *auth.DeviceKey, pin string, _ time.Time) error {
	if f.pin != nil {
		return f.pin(k, pin)
	}
	return nil
}

func (f *fakeDeviceStore) GetUserByID(_ context.Context, id int) (*auth.User, error) {
	if f.user != nil {
		return f.user(id)
	}
	return &auth.User{ID: id, Username: "alice", Role: auth.RoleUser, Status: auth.StatusActive}, nil
}

func (f *fakeDeviceStore) UseDeviceKey(_ context.Context, id int64, _ string) (auth.Status, auth.Role, error) {
	if f.use != nil {
		return f.use(id)
	}
	f.touched = true
	return auth.StatusActive, auth.RoleUser, nil
}

func (f *fakeDeviceStore) DeviceProfiles(_ context.Context, callerID int64) ([]auth.DeviceKey, error) {
	if f.profiles != nil {
		return f.profiles(callerID)
	}
	return []auth.DeviceKey{{ID: 7, UserID: 3, Username: "alice"}}, nil
}

// errPGDown carries internals (host, port) that must never reach the client.
var errPGDown = errors.New("dial tcp 10.0.0.5:5432: connect: connection refused")

func serveDeviceRoute(t *testing.T, method string, h gin.HandlerFunc) (*httptest.ResponseRecorder, map[string]any) {
	t.Helper()
	gin.SetMode(gin.TestMode)
	r := gin.New()
	r.Handle(method, "/x", h)
	req := httptest.NewRequest(method, "/x", strings.NewReader(`{}`))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Authorization", "Device "+auth.DeviceKeyPrefix+"abc")
	w := httptest.NewRecorder()
	r.ServeHTTP(w, req)
	return w, decodeBody(t, w)
}

func decodeBody(t *testing.T, w *httptest.ResponseRecorder) map[string]any {
	t.Helper()
	out := map[string]any{}
	if err := json.Unmarshal(w.Body.Bytes(), &out); err != nil {
		t.Fatalf("body %q: %v", w.Body, err)
	}
	return out
}

func assertNoLeak(t *testing.T, w *httptest.ResponseRecorder) {
	t.Helper()
	if strings.Contains(w.Body.String(), "10.0.0.5") || strings.Contains(w.Body.String(), "refused") {
		t.Fatalf("internal error leaked to the client: %s", w.Body)
	}
}

func testTM() *auth.TokenManager {
	return auth.NewTokenManager([]byte("0123456789abcdef0123456789abcdef"), time.Minute)
}

func TestDeviceSession_StatusByFailure(t *testing.T) {
	cases := []struct {
		name     string
		store    *fakeDeviceStore
		wantCode int
		wantSlug string
	}{
		{"unknown or revoked key", &fakeDeviceStore{lookup: func(string) (*auth.DeviceKey, error) { return nil, auth.ErrDeviceKeyInvalid }}, http.StatusUnauthorized, codeInvalidDeviceKey},
		{"key lookup DB down", &fakeDeviceStore{lookup: func(string) (*auth.DeviceKey, error) { return nil, errPGDown }}, http.StatusServiceUnavailable, "service_unavailable"},
		{"user deleted after lookup", &fakeDeviceStore{user: func(int) (*auth.User, error) { return nil, auth.ErrUserNotFound }}, http.StatusUnauthorized, codeInvalidDeviceKey},
		{"user load DB down", &fakeDeviceStore{user: func(int) (*auth.User, error) { return nil, errPGDown }}, http.StatusServiceUnavailable, "service_unavailable"},
		{"PIN check DB down", &fakeDeviceStore{pin: func(*auth.DeviceKey, string) error { return errPGDown }}, http.StatusServiceUnavailable, "service_unavailable"},
		{"key revoked before issuing", &fakeDeviceStore{use: func(int64) (auth.Status, auth.Role, error) { return "", "", auth.ErrDeviceKeyInvalid }}, http.StatusUnauthorized, codeInvalidDeviceKey},
		{"key use DB down", &fakeDeviceStore{use: func(int64) (auth.Status, auth.Role, error) { return "", "", errPGDown }}, http.StatusServiceUnavailable, "service_unavailable"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			w, body := serveDeviceRoute(t, http.MethodPost, DeviceSession(tc.store, testTM()))
			if w.Code != tc.wantCode || body["code"] != tc.wantSlug {
				t.Fatalf("got %d %v, want %d code=%s", w.Code, body, tc.wantCode, tc.wantSlug)
			}
			assertNoLeak(t, w)
			if tc.store.touched {
				t.Fatal("a failed session must not touch the key")
			}
		})
	}
}

func TestDeviceSession_OK(t *testing.T) {
	store := &fakeDeviceStore{}
	w, body := serveDeviceRoute(t, http.MethodPost, DeviceSession(store, testTM()))
	if w.Code != http.StatusOK || body["access"] == "" || body["deviceId"] != "tv-1" || !store.touched {
		t.Fatalf("got %d %v touched=%v", w.Code, body, store.touched)
	}
}

func TestDeviceProfiles_StatusByFailure(t *testing.T) {
	invalid := &fakeDeviceStore{lookup: func(string) (*auth.DeviceKey, error) { return nil, auth.ErrDeviceKeyInvalid }}
	if w, body := serveDeviceRoute(t, http.MethodGet, DeviceProfiles(invalid)); w.Code != http.StatusUnauthorized || body["code"] != codeInvalidDeviceKey {
		t.Fatalf("invalid key: %d %v", w.Code, body)
	}
	down := &fakeDeviceStore{lookup: func(string) (*auth.DeviceKey, error) { return nil, errPGDown }}
	w, body := serveDeviceRoute(t, http.MethodGet, DeviceProfiles(down))
	if w.Code != http.StatusServiceUnavailable || body["code"] != "service_unavailable" {
		t.Fatalf("lookup down: %d %v", w.Code, body)
	}
	assertNoLeak(t, w)
	listDown := &fakeDeviceStore{profiles: func(int64) ([]auth.DeviceKey, error) { return nil, errPGDown }}
	w, body = serveDeviceRoute(t, http.MethodGet, DeviceProfiles(listDown))
	if w.Code != http.StatusServiceUnavailable || body["code"] != "service_unavailable" {
		t.Fatalf("profiles query down: %d %v", w.Code, body)
	}
	assertNoLeak(t, w)
	revoked := &fakeDeviceStore{profiles: func(int64) ([]auth.DeviceKey, error) { return nil, auth.ErrDeviceKeyInvalid }}
	if w, body := serveDeviceRoute(t, http.MethodGet, DeviceProfiles(revoked)); w.Code != http.StatusUnauthorized || body["code"] != codeInvalidDeviceKey || body["profiles"] != nil {
		t.Fatalf("revoked since lookup: %d %v", w.Code, body)
	}
	if w, body := serveDeviceRoute(t, http.MethodGet, DeviceProfiles(&fakeDeviceStore{})); w.Code != http.StatusOK || body["deviceId"] != "tv-1" {
		t.Fatalf("ok: %d %v", w.Code, body)
	}
}

// A client that hung up mid-lookup is not a server failure: bodiless 499.
func TestDeviceSession_ClientGoneIs499(t *testing.T) {
	gin.SetMode(gin.TestMode)
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	store := &fakeDeviceStore{lookup: func(string) (*auth.DeviceKey, error) { return nil, context.Canceled }}
	r := gin.New()
	r.POST("/x", DeviceSession(store, testTM()))
	req := httptest.NewRequest(http.MethodPost, "/x", nil).WithContext(ctx)
	w := httptest.NewRecorder()
	r.ServeHTTP(w, req)
	if w.Code != 499 || w.Body.Len() != 0 {
		t.Fatalf("got %d %q, want bodiless 499", w.Code, w.Body)
	}
}
