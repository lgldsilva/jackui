package handlers

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/gin-gonic/gin"
	"github.com/lgldsilva/jackui/internal/auth"
	"github.com/lgldsilva/jackui/internal/dbtest"
)

// countDeviceKeys counts userID's device_keys rows: all of them and the
// active (non-revoked) ones.
func countDeviceKeys(t *testing.T, e *deviceEnv, userID int) (all, active int) {
	t.Helper()
	if err := e.db.QueryRow(
		"SELECT COUNT(*), COUNT(*) FILTER (WHERE revoked_at IS NULL) FROM device_keys WHERE user_id = $1", userID,
	).Scan(&all, &active); err != nil {
		t.Fatal(err)
	}
	return all, active
}

// Regression (#390 follow-up): the session used to be signed AFTER the key was
// stored, so a signing failure left an active device_keys row that was never
// delivered (an orphan until the next pairing) — and, since storing a key
// revokes the user's previous key on the same device, it also killed the key
// the TV still held. The session is now signed first: a 500 pairing_consumed
// stores nothing and leaves the previous pairing untouched.
func TestDeviceToken_SigningFailureStoresNoDeviceKey(t *testing.T) {
	for _, tc := range []struct {
		name string
		tm   deviceSigner
	}{
		{"access signing fails", brokenSigner{}},
		{"media signing fails", brokenSigner{mediaOnly: true}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			e := newDeviceEnv(t)
			old := e.pair(t, e.alice, "tv-77")["deviceKey"].(string)
			flow := auth.NewDeviceFlow()
			code := approvedDeviceCode(t, flow, e.alice.ID)
			h := DeviceToken(flow, e.store, tc.tm)
			status, body, _ := pollDeviceToken(t, h, code)
			if status != http.StatusInternalServerError || body["code"] != codePairingConsumed || body["error"] != errTokenSigningFailed {
				t.Fatalf("got %d %v, want 500 %s", status, body, codePairingConsumed)
			}
			if all, active := countDeviceKeys(t, e, e.alice.ID); all != 1 || active != 1 {
				t.Fatalf("device_keys rows = %d (active %d), want only the previous pairing's", all, active)
			}
			if _, err := e.store.LookupDeviceKey(context.Background(), old); err != nil {
				t.Fatalf("the previous key must survive a failed re-pairing: %v", err)
			}
			if status, body, _ := pollDeviceToken(t, h, code); status != http.StatusBadRequest || body["error"] != auth.DeviceErrExpired {
				t.Fatalf("the pairing must stay consumed: %d %v", status, body)
			}
		})
	}
}

// The same rule without a database: a failed signature never reaches the store.
func TestDeviceToken_SigningFailureNeverCallsCreate(t *testing.T) {
	flow := auth.NewDeviceFlow()
	store := &fakeDeviceStore{create: func(int, auth.DeviceKeyMeta) (string, int64, error) {
		t.Error("CreateDeviceKey called although the session could not be signed")
		return "jkd_fake", 1, nil
	}}
	if status, body, _ := pollDeviceToken(t, DeviceToken(flow, store, brokenSigner{}), approvedDeviceCode(t, flow, 3)); status != http.StatusInternalServerError || body["code"] != codePairingConsumed {
		t.Fatalf("got %d %v", status, body)
	}
}

// respondIfInactive fails closed: only StatusActive (and the legacy empty
// status) passes. An unknown status (users.status has no CHECK constraint)
// used to be let through as active.
func TestRespondIfInactive_FailsClosed(t *testing.T) {
	cases := []struct {
		status     auth.Status
		wantRefuse bool
		wantStatus string
	}{
		{auth.StatusActive, false, ""},
		{auth.StatusPending, true, "pending"},
		{auth.StatusDisabled, true, "disabled"},
		{auth.StatusLegacyActive, false, ""},
		{"suspended", true, "disabled"},
	}
	for _, tc := range cases {
		t.Run(string(tc.status), func(t *testing.T) {
			gin.SetMode(gin.TestMode)
			w := httptest.NewRecorder()
			c, _ := gin.CreateTestContext(w)
			c.Request = httptest.NewRequest(http.MethodPost, "/x", nil)
			if got := respondIfInactive(c, tc.status); got != tc.wantRefuse {
				t.Fatalf("respondIfInactive(%q) = %v, want %v", tc.status, got, tc.wantRefuse)
			}
			if !tc.wantRefuse {
				if w.Body.Len() != 0 {
					t.Fatalf("an active account must get no answer here: %s", w.Body)
				}
				return
			}
			body := decodeBody(t, w)
			if w.Code != http.StatusForbidden || body["status"] != tc.wantStatus {
				t.Fatalf("got %d %v, want 403 status=%s", w.Code, body, tc.wantStatus)
			}
			if strings.Contains(w.Body.String(), "suspended") {
				t.Fatalf("an unknown status must not be echoed: %s", w.Body)
			}
		})
	}
}

// End to end on PostgreSQL: a paired key whose user has an unknown status gets
// no session (403) and keeps its key.
func TestDeviceSession_UnknownStatusRefused(t *testing.T) {
	e := newDeviceEnv(t)
	key := e.pair(t, e.alice, "tv-odd")["deviceKey"].(string)
	if _, err := e.db.Exec("UPDATE users SET status = 'suspended' WHERE id = $1", e.alice.ID); err != nil {
		t.Fatal(err)
	}
	w, body := e.do(http.MethodPost, "/api/auth/device/session", "Device "+key, nil)
	if w.Code != http.StatusForbidden || body["access"] != nil || body["status"] != "disabled" {
		t.Fatalf("got %d %v, want 403 and no session", w.Code, body)
	}
	if _, err := e.store.LookupDeviceKey(context.Background(), key); err != nil {
		t.Fatalf("a refused account keeps its key: %v", err)
	}
}

// A user disabled between the user load and the key claim is refused by
// UseDeviceKey's re-read — and that refused attempt is no longer stamped as a
// use (last_used_at / last_ip stay as they were).
func TestDeviceSession_DisabledInWindowIsNotStamped(t *testing.T) {
	e := newDeviceEnv(t)
	key := e.pair(t, e.alice, "tv-race")["deviceKey"].(string)
	if _, err := e.db.Exec("UPDATE device_keys SET last_used_at = NULL, last_ip = 'before' WHERE user_id = $1", e.alice.ID); err != nil {
		t.Fatal(err)
	}
	e.mountRace(&raceStore{Store: e.store, afterUser: func() {
		if err := e.store.SetStatus(context.Background(), e.alice.ID, auth.StatusDisabled); err != nil {
			t.Error(err)
		}
	}})
	w, body := e.do(http.MethodPost, "/api/auth/device/session", "Device "+key, nil)
	if w.Code != http.StatusForbidden || body["status"] != "disabled" || body["access"] != nil {
		t.Fatalf("got %d %v, want 403 status=disabled", w.Code, body)
	}
	k, err := e.store.LookupDeviceKey(context.Background(), key)
	if err != nil {
		t.Fatal(err)
	}
	if k.LastUsedAt != nil || k.LastIP != "before" {
		t.Fatalf("a refused attempt was stamped as a use: %+v", k)
	}
}

// Passkey login fails closed too: an unknown status gets the disabled 403
// before any assertion is checked, never a session.
func TestPasskeyLoginFinish_UnknownStatusRefused(t *testing.T) {
	gin.SetMode(gin.TestMode)
	db := dbtest.NewDB(t)
	store, err := auth.New(db)
	if err != nil {
		t.Fatal(err)
	}
	id, err := store.CreateUser(context.Background(), "odduser", "password123456", auth.RoleUser)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec("UPDATE users SET status = 'suspended' WHERE id = $1", id); err != nil {
		t.Fatal(err)
	}
	w := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(w)
	c.Request = httptest.NewRequest(http.MethodPost, "/api/auth/passkey/login/finish?username=odduser", nil)
	PasskeyLoginFinish(store, nil, &auth.WAManager{})(c)
	if body := decodeBody(t, w); w.Code != http.StatusForbidden || body["status"] != "disabled" || body["access"] != nil {
		t.Fatalf("got %d %v, want 403 status=disabled", w.Code, body)
	}
}

// The refresh/media rule fails closed as well: an unknown status is refused
// (sessions revoked) and reported as disabled, never echoed. The legacy empty
// status still passes (TestMediaToken_EmptyStatusTreatedAsActive).
func TestRejectInactiveAccount_FailsClosed(t *testing.T) {
	gin.SetMode(gin.TestMode)
	store, err := auth.New(dbtest.NewDB(t))
	if err != nil {
		t.Fatal(err)
	}
	for _, st := range []auth.Status{"suspended", "Active"} {
		w := httptest.NewRecorder()
		c, _ := gin.CreateTestContext(w)
		c.Request = httptest.NewRequest(http.MethodPost, "/x", nil)
		if !rejectInactiveAccount(context.Background(), c, store, &auth.User{ID: 1, Status: st}) {
			t.Fatalf("status %q let through", st)
		}
		body := decodeBody(t, w)
		if w.Code != http.StatusForbidden || body["error"] != "account inactive" || body["status"] != "disabled" || strings.Contains(w.Body.String(), string(st)) {
			t.Fatalf("status %q: got %d %s", st, w.Code, w.Body)
		}
	}
}
