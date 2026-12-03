package handlers

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"testing"

	"github.com/gin-gonic/gin"
	"github.com/lgldsilva/jackui/internal/config"
	"github.com/lgldsilva/jackui/internal/jackett"
	"github.com/lgldsilva/jackui/internal/streamer"
)

func putConfig(t *testing.T, router *gin.Engine, jc jackettConfigResponse) {
	t.Helper()
	body, _ := json.Marshal(configUpdateRequest{Port: 8989, Jackett: jc})
	req := httptest.NewRequest(http.MethodPut, "/api/config", bytes.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	w := httptest.NewRecorder()
	router.ServeHTTP(w, req)
	if w.Code != http.StatusOK {
		t.Fatalf("PUT /api/config = %d; body=%s", w.Code, w.Body.String())
	}
}

// Saving an empty Jackett URL must stop trusting the previous Jackett host in
// the SSRF guard, like the search client already stops using it.
func TestUpdateConfig_ClearingJackettURLDropsTrust(t *testing.T) {
	gin.SetMode(gin.TestMode)
	cfg := &config.Config{Port: 8989}
	srv := streamer.NewForTesting()
	router := gin.New()
	router.PUT("/api/config", UpdateConfig(cfg, filepath.Join(t.TempDir(), "config.yaml"), jackett.New("", ""), srv))

	putConfig(t, router, jackettConfigResponse{URL: "http://jackett.lan:9117", APIKey: "k"})
	if got := srv.TrustedFetchAddrs(); len(got) != 1 || got[0] != "jackett.lan:9117" {
		t.Fatalf("setup: TrustedFetchAddrs = %q", got)
	}

	putConfig(t, router, jackettConfigResponse{URL: "", APIKey: "k"})
	if got := srv.TrustedFetchAddrs(); len(got) != 0 {
		t.Fatalf("TrustedFetchAddrs after clearing the URL = %q, want none", got)
	}
}
