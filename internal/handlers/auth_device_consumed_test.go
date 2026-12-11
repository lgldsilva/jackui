package handlers

import (
	"bytes"
	"errors"
	"log/slog"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/lgldsilva/jackui/internal/auth"
)

// brokenSigner fails DeviceToken at its very last step — after flow.Poll
// consumed the single-use pairing and the key was stored. mediaOnly fails only
// the second signature, so a half-signed session is never sent either.
type brokenSigner struct{ mediaOnly bool }

var errSignerKey = errors.New("hsm key 10.0.0.9 unavailable")

func (b brokenSigner) SignDeviceAccess(u *auth.User) (string, time.Time, error) {
	if b.mediaOnly {
		return testTM().SignDeviceAccess(u)
	}
	return "", time.Time{}, errSignerKey
}

func (brokenSigner) SignDeviceMedia(*auth.User) (string, time.Time, error) {
	return "", time.Time{}, errSignerKey
}

// Regression (#389 follow-up): a TV used to tell "the server burnt my code" from
// "something in front of the handler failed" by matching two English messages.
// Every failure AFTER flow.Poll consumed the code now carries the stable
// code=pairing_consumed (the messages stay, for clients from before it).
func TestDeviceToken_PostConsumeFailuresArePairingConsumed(t *testing.T) {
	cases := []struct {
		name       string
		store      *fakeDeviceStore
		tm         deviceSigner
		wantStatus int
		wantError  string
	}{
		{"approver load DB down", &fakeDeviceStore{user: func(int) (*auth.User, error) { return nil, errPGDown }}, testTM(), http.StatusServiceUnavailable, deviceUnavailableMsg},
		{"key persist DB down", &fakeDeviceStore{create: func(int, auth.DeviceKeyMeta) (string, int64, error) { return "", 0, errPGDown }}, testTM(), http.StatusServiceUnavailable, deviceUnavailableMsg},
		{"access signing fails", &fakeDeviceStore{}, brokenSigner{}, http.StatusInternalServerError, errTokenSigningFailed},
		{"media signing fails", &fakeDeviceStore{}, brokenSigner{mediaOnly: true}, http.StatusInternalServerError, errTokenSigningFailed},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			flow := auth.NewDeviceFlow()
			code := approvedDeviceCode(t, flow, 3)
			status, body, raw := pollDeviceToken(t, DeviceToken(flow, tc.store, tc.tm), code)
			if status != tc.wantStatus || body["code"] != codePairingConsumed || body["error"] != tc.wantError || len(body) != 2 {
				t.Fatalf("got %d %v, want exactly {error:%q, code:%s} with %d", status, body, tc.wantError, codePairingConsumed, tc.wantStatus)
			}
			if strings.Contains(raw, "10.0.0") || strings.Contains(raw, "refused") || strings.Contains(raw, "jkd_") {
				t.Fatalf("internals or the key leaked: %s", raw)
			}
			// The code really is spent: polling it again can only say expired_token.
			status, body, _ = pollDeviceToken(t, DeviceToken(flow, &fakeDeviceStore{}, testTM()), code)
			if status != http.StatusBadRequest || body["error"] != auth.DeviceErrExpired {
				t.Fatalf("re-poll got %d %v, want 400 %s", status, body, auth.DeviceErrExpired)
			}
		})
	}
}

// Answers given BEFORE the code is consumed (or terminal ones) never claim it was.
func TestDeviceToken_PreConsumeAndTerminalAnswersAreNotPairingConsumed(t *testing.T) {
	flow := auth.NewDeviceFlow()
	pending, _, err := flow.Start(auth.DeviceKeyMeta{DeviceID: "tv-1", Name: "TV"})
	if err != nil {
		t.Fatal(err)
	}
	h := DeviceToken(flow, &fakeDeviceStore{}, brokenSigner{})
	for _, dc := range []string{pending, "unknown-code", ""} {
		status, body, _ := pollDeviceToken(t, h, dc)
		if status != http.StatusBadRequest || body["code"] == codePairingConsumed {
			t.Fatalf("poll %q got %d %v, want a 400 without %s", dc, status, body, codePairingConsumed)
		}
	}
	denied := &fakeDeviceStore{user: func(int) (*auth.User, error) { return nil, auth.ErrUserNotFound }}
	code := approvedDeviceCode(t, flow, 3)
	status, body, _ := pollDeviceToken(t, DeviceToken(flow, denied, testTM()), code)
	if status != http.StatusBadRequest || body["error"] != auth.DeviceErrDenied || body["code"] == codePairingConsumed {
		t.Fatalf("denied got %d %v", status, body)
	}
}

// A TV that hung up gets a bodiless 499, but the burnt pairing is still logged.
func TestDeviceToken_PairingConsumedClientGoneIs499AndLogged(t *testing.T) {
	var logs bytes.Buffer
	prev := slog.Default()
	slog.SetDefault(slog.New(slog.NewTextHandler(&logs, nil)))
	t.Cleanup(func() { slog.SetDefault(prev) })
	flow := auth.NewDeviceFlow()
	code := approvedDeviceCode(t, flow, 3)
	w := callGone(DeviceToken(flow, &fakeDeviceStore{}, brokenSigner{}), http.MethodPost, "/api/auth/device/token", `{"deviceCode":"`+code+`"}`, nil, nil)
	if w.Code != 499 || w.Body.Len() != 0 {
		t.Fatalf("got %d %q, want bodiless 499", w.Code, w.Body)
	}
	if !strings.Contains(logs.String(), "sign device session failed after the pairing was consumed") {
		t.Fatalf("burnt pairing not logged: %q", logs.String())
	}
}
