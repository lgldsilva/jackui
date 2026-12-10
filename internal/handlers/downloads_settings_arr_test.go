package handlers

import (
	"net/http"
	"path/filepath"
	"strings"
	"testing"

	"github.com/gin-gonic/gin"

	"github.com/lgldsilva/jackui/internal/config"
)

// arrPromoteConfig: auto-promote off, SharedDir under the given mount layout.
func arrPromoteConfig(shared string) *config.Config {
	cfg := queueConfigForTest()
	cfg.DownloadsQueue.AutoPromoteArr = false
	cfg.Stream.SharedDir = shared
	cfg.External.Mounts = []config.ExternalMount{
		{Name: "media", Path: "/m/media"},
		{Name: "vault", Path: "/m/media/vault", Encrypt: true},
	}
	return cfg
}

const arrOnBody = `{"maxActive":3,"maxConcurrentVerify":1,"stallThresholdMin":5,"maxStalls":3,"autoPromoteArr":true}`

func TestDownloadsUpdateSettings_RefusesArrPromoteIntoEncrypted(t *testing.T) {
	gin.SetMode(gin.TestMode)
	cfg := arrPromoteConfig("/m/media/vault/shared")
	path := filepath.Join(t.TempDir(), "config.yaml")
	w := invokeCoverageHandler(t, DownloadsUpdateSettings(cfg, path, nil), http.MethodPut, "/api/downloads/settings", arrOnBody)
	if w.Code != http.StatusBadRequest || !strings.Contains(w.Body.String(), "encrypted mount") {
		t.Fatalf("status = %d body = %s, want 400 encrypted-mount refusal", w.Code, w.Body.String())
	}
	if cfg.DownloadsQueue.AutoPromoteArr {
		t.Error("refused setting was applied")
	}
}

func TestRefuseArrPromoteOnEncrypted_Allowed(t *testing.T) {
	on := downloadsQueueBody{AutoPromoteArr: true}
	off := downloadsQueueBody{}
	cases := []struct {
		name   string
		shared string
		wasOn  bool
		body   downloadsQueueBody
	}{
		{"plaintext shared", "/m/media/shared", false, on},
		{"near-miss sibling", "/m/media/vaultish", false, on},
		{"no shared dir", "", false, on},
		{"turning off", "/m/media/vault", false, off},
		{"already on (env) keeps other knobs savable", "/m/media/vault", true, on},
	}
	for _, tc := range cases {
		cfg := arrPromoteConfig(tc.shared)
		cfg.DownloadsQueue.AutoPromoteArr = tc.wasOn
		b := tc.body
		if msg := refuseArrPromoteOnEncrypted(cfg, &b); msg != "" {
			t.Errorf("%s: refused with %q", tc.name, msg)
		}
	}
}
