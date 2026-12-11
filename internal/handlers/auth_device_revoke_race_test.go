package handlers

import (
	"context"
	"net/http"
	"testing"

	"github.com/gin-gonic/gin"
	"github.com/lgldsilva/jackui/internal/auth"
)

// raceStore is the real PG store with a hook that runs inside the window the
// handler cannot see: after the key was looked up / its user loaded, before
// the session or profile list is issued.
type raceStore struct {
	*auth.Store
	afterLookup func()
	afterUser   func()
}

func (s *raceStore) LookupDeviceKey(ctx context.Context, plain string) (*auth.DeviceKey, error) {
	k, err := s.Store.LookupDeviceKey(ctx, plain)
	if err == nil && s.afterLookup != nil {
		s.afterLookup()
	}
	return k, err
}

func (s *raceStore) GetUserByID(ctx context.Context, id int) (*auth.User, error) {
	u, err := s.Store.GetUserByID(ctx, id)
	if err == nil && s.afterUser != nil {
		s.afterUser()
	}
	return u, err
}

// mountRace serves the two Device-key routes over st on a fresh engine.
func (e *deviceEnv) mountRace(st *raceStore) {
	e.r = gin.New()
	e.r.POST("/api/auth/device/session", DeviceSession(st, e.tm))
	e.r.GET("/api/auth/device/profiles", DeviceProfiles(st))
}

func assertInvalidKey(t *testing.T, code int, body map[string]any) {
	t.Helper()
	if code != http.StatusUnauthorized || body["code"] != codeInvalidDeviceKey || body["access"] != nil || body["profiles"] != nil {
		t.Fatalf("got %d %v, want 401 code=%s and nothing issued", code, body, codeInvalidDeviceKey)
	}
}

// A PIN-less key revoked after LookupDeviceKey (and after its user loaded)
// must not mint a session: nothing re-checks revoked_at for it otherwise.
func TestDeviceSession_PinlessKeyRevokedBeforeSigning(t *testing.T) {
	e := newDeviceEnv(t)
	tok := e.pair(t, e.alice, "tv-race")
	id := int64(tok["deviceKeyId"].(float64))
	e.mountRace(&raceStore{Store: e.store, afterUser: func() {
		if err := e.store.RevokeDeviceKey(context.Background(), id, e.alice.ID); err != nil {
			t.Error(err)
		}
	}})
	w, body := e.do(http.MethodPost, "/api/auth/device/session", "Device "+tok["deviceKey"].(string), nil)
	assertInvalidKey(t, w.Code, body)
}

// The user deleted in the same window (the delete cascades to the key) is as
// dead as a revoked key.
func TestDeviceSession_UserDeletedBeforeSigning(t *testing.T) {
	e := newDeviceEnv(t)
	tok := e.pair(t, e.alice, "tv-race")
	e.mountRace(&raceStore{Store: e.store, afterUser: func() {
		if err := e.store.DeleteUser(context.Background(), e.alice.ID); err != nil {
			t.Error(err)
		}
	}})
	w, body := e.do(http.MethodPost, "/api/auth/device/session", "Device "+tok["deviceKey"].(string), nil)
	assertInvalidKey(t, w.Code, body)
}

// The profile picker of a key revoked right after its lookup must not list
// the device's users.
func TestDeviceProfiles_KeyRevokedAfterLookup(t *testing.T) {
	e := newDeviceEnv(t)
	tok := e.pair(t, e.alice, "tv-race")
	e.pair(t, e.bob, "tv-race")
	id := int64(tok["deviceKeyId"].(float64))
	e.mountRace(&raceStore{Store: e.store, afterLookup: func() {
		if err := e.store.RevokeDeviceKey(context.Background(), id, -1); err != nil {
			t.Error(err)
		}
	}})
	w, body := e.do(http.MethodGet, "/api/auth/device/profiles", "Device "+tok["deviceKey"].(string), nil)
	assertInvalidKey(t, w.Code, body)
}

// Without a concurrent revocation the same wiring still issues the session
// and records the use.
func TestDeviceSession_LiveKeyStillIssuesAndTouches(t *testing.T) {
	e := newDeviceEnv(t)
	tok := e.pair(t, e.alice, "tv-race")
	e.mountRace(&raceStore{Store: e.store})
	key := tok["deviceKey"].(string)
	w, body := e.do(http.MethodPost, "/api/auth/device/session", "Device "+key, nil)
	if w.Code != http.StatusOK || body["access"] == nil {
		t.Fatalf("session = %d %v", w.Code, body)
	}
	k, err := e.store.LookupDeviceKey(context.Background(), key)
	if err != nil || k.LastUsedAt == nil {
		t.Fatalf("use not recorded: %+v %v", k, err)
	}
	w, body = e.do(http.MethodGet, "/api/auth/device/profiles", "Device "+key, nil)
	if w.Code != http.StatusOK || len(body["profiles"].([]any)) != 1 {
		t.Fatalf("profiles = %d %v", w.Code, body)
	}
}

// A user disabled in the same window gets the inactive answer (403, the key is
// kept for when the account is re-enabled), never a session signed from the
// copy loaded before the disable.
func TestDeviceSession_UserDisabledBeforeSigning(t *testing.T) {
	e := newDeviceEnv(t)
	tok := e.pair(t, e.alice, "tv-race")
	e.mountRace(&raceStore{Store: e.store, afterUser: func() {
		if err := e.store.SetStatus(context.Background(), e.alice.ID, auth.StatusDisabled); err != nil {
			t.Error(err)
		}
	}})
	w, body := e.do(http.MethodPost, "/api/auth/device/session", "Device "+tok["deviceKey"].(string), nil)
	if w.Code != http.StatusForbidden || body["status"] != "disabled" || body["access"] != nil {
		t.Fatalf("got %d %v, want 403 status=disabled and no session", w.Code, body)
	}
}

// A role change in the same window is signed with the CURRENT role.
func TestDeviceSession_RoleChangedBeforeSigning(t *testing.T) {
	e := newDeviceEnv(t)
	tok := e.pair(t, e.bob, "tv-race")
	e.mountRace(&raceStore{Store: e.store, afterUser: func() {
		if _, err := e.db.ExecContext(context.Background(), "UPDATE users SET role = $1 WHERE id = $2", string(auth.RoleGuest), e.bob.ID); err != nil {
			t.Error(err)
		}
	}})
	w, body := e.do(http.MethodPost, "/api/auth/device/session", "Device "+tok["deviceKey"].(string), nil)
	if w.Code != http.StatusOK {
		t.Fatalf("session = %d %v", w.Code, body)
	}
	claims, err := e.tm.ParseAccess(body["access"].(string))
	if err != nil || claims.Role != auth.RoleGuest || body["user"].(map[string]any)["role"] != string(auth.RoleGuest) {
		t.Fatalf("signed role = %+v (%v), user = %v; want guest", claims, err, body["user"])
	}
}
