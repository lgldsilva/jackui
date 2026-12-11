package main

// openapi_device_test.go — #377: the device-pairing routes answer what
// docs/api/openapi.yaml documents (camelCase fields, invalid_device_key code).

import (
	"context"
	"net/http"
	"net/http/httptest"
	"os"
	"testing"
	"time"

	"github.com/getkin/kin-openapi/openapi3"
	"github.com/getkin/kin-openapi/routers/legacy"
	"github.com/gin-gonic/gin"

	"github.com/lgldsilva/jackui/internal/auth"
	"github.com/lgldsilva/jackui/internal/config"
	"github.com/lgldsilva/jackui/internal/mailer"
	"github.com/lgldsilva/jackui/internal/streamer"
	"github.com/lgldsilva/jackui/internal/subtitles"
	"github.com/lgldsilva/jackui/internal/transcode"
)

func TestOpenAPIDeviceResponsesValidate(t *testing.T) {
	gin.SetMode(gin.TestMode)
	raw, err := os.ReadFile("../../docs/api/openapi.yaml")
	if err != nil {
		t.Fatalf("read spec: %v", err)
	}
	doc, err := openapi3.NewLoader().LoadFromData(raw)
	if err != nil {
		t.Fatalf("parse spec: %v", err)
	}
	if err := doc.Validate(context.Background()); err != nil {
		t.Fatalf("spec invalid: %v", err)
	}
	router, err := legacy.NewRouter(doc)
	if err != nil {
		t.Fatalf("spec router: %v", err)
	}
	mgr, err := transcode.NewHLSManager(t.TempDir())
	if err != nil {
		t.Fatalf("NewHLSManager: %v", err)
	}
	server := httptest.NewServer(setupRouter(&appDeps{
		cfg:            &config.Config{},
		mlr:            mailer.New(config.SMTPConfig{}),
		streamSrv:      streamer.NewForTesting(),
		hlsMgr:         mgr,
		subtitleClient: subtitles.New("", "", "", t.TempDir()),
		authStore:      &auth.Store{},
		tokenMgr:       auth.NewTokenManager([]byte("test-secret-0123456789abcdef0123"), 15*time.Minute),
		deviceFlow:     auth.NewDeviceFlow(),
		deviceLockout:  auth.NewLockout(3, time.Minute),
	}))
	defer server.Close()

	resp, start := doRequest(t, server, http.MethodPost, "/api/auth/device/start", `{"deviceId":"tv-1","name":"Sala"}`)
	if resp.StatusCode != http.StatusOK || start["deviceCode"] == nil || start["verificationPath"] == nil {
		t.Fatalf("start = %d %v", resp.StatusCode, start)
	}
	validateAgainstSpec(t, router, resp)

	resp, poll := doRequest(t, server, http.MethodPost, "/api/auth/device/token", `{"deviceCode":"`+start["deviceCode"].(string)+`"}`)
	if resp.StatusCode != http.StatusBadRequest || poll["error"] != auth.DeviceErrPending {
		t.Fatalf("token = %d %v", resp.StatusCode, poll)
	}
	validateAgainstSpec(t, router, resp)

	// No "Device jkd_…" header: refused before the database is touched.
	for _, tc := range []struct{ method, path string }{
		{http.MethodPost, "/api/auth/device/session"},
		{http.MethodGet, "/api/auth/device/profiles"},
	} {
		resp, body := doRequest(t, server, tc.method, tc.path, "")
		if resp.StatusCode != http.StatusUnauthorized || body["code"] != "invalid_device_key" {
			t.Fatalf("%s = %d %v, want 401 invalid_device_key", tc.path, resp.StatusCode, body)
		}
		validateAgainstSpec(t, router, resp)
	}
}
