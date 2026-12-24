package main

import (
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/lgldsilva/jackui/internal/auth"
	"github.com/lgldsilva/jackui/internal/config"
	"github.com/lgldsilva/jackui/internal/edgelibrary"
	"github.com/lgldsilva/jackui/internal/local"
	"gopkg.in/yaml.v3"
)

type edgePlaybackFileConfig struct {
	External config.ExternalConfig `yaml:"external"`
}

func edgePlaybackTestRouter(t *testing.T, enabled bool, mounts []config.ExternalMount) (*gin.Engine, *auth.TokenManager, *[]string, func()) {
	t.Helper()
	gin.SetMode(gin.TestMode)
	seen := []string{}
	primary := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		seen = append(seen, r.Method+" "+r.URL.RequestURI())
		_, _ = w.Write([]byte("from-primary"))
	}))
	flag := "false"
	if enabled {
		flag = "true"
	}
	t.Setenv("JACKUI_EDGE_LOCAL_PLAYBACK", flag)
	t.Setenv("JACKUI_NODE_ROLE", config.NodeRoleEdge)
	t.Setenv("JACKUI_PRIMARY_URL", primary.URL)
	fileData, err := yaml.Marshal(edgePlaybackFileConfig{External: config.ExternalConfig{Mounts: mounts}})
	if err != nil {
		primary.Close()
		t.Fatal(err)
	}
	configPath := filepath.Join(t.TempDir(), "config.yaml")
	if err := os.WriteFile(configPath, fileData, 0o600); err != nil {
		primary.Close()
		t.Fatal(err)
	}
	cfg, err := config.Load(configPath)
	if err != nil {
		primary.Close()
		t.Fatal(err)
	}
	deps := routerDeps(t, cfg.Node)
	deps.cfg = cfg
	manager := auth.NewTokenManager([]byte("test-secret-key-32-bytes-long!!"), time.Minute)
	deps.tokenMgr = manager
	if cfg.Node.EdgeLocalPlayback {
		// Nothing published yet: every library of this node is unavailable.
		deps.localBrowser = local.NewBrowser(cfg.External.Mounts)
		deps.useEdgeNode(edgelibrary.NewNode(edgelibrary.NodeConfig{Mounts: cfg.External.Mounts, Browser: deps.localBrowser}))
	}
	return setupRouter(deps), manager, &seen, primary.Close
}

func playbackRequest(t *testing.T, r http.Handler, token, method, path string) *httptest.ResponseRecorder {
	t.Helper()
	req := httptest.NewRequest(method, path, nil)
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	w := httptest.NewRecorder()
	r.ServeHTTP(w, req)
	return w
}

func TestEdgePlaybackFlagOffPreservesLegacyRelay(t *testing.T) {
	mounts := []config.ExternalMount{{Name: "Drive", Path: t.TempDir(), PlaybackLibraryID: "main-library"}}
	r, manager, seen, closePrimary := edgePlaybackTestRouter(t, false, mounts)
	defer closePrimary()
	access, _, err := manager.SignAccess(&auth.User{ID: 9, Username: "viewer", Role: auth.RoleUser})
	if err != nil {
		t.Fatal(err)
	}
	for _, request := range []struct{ method, path string }{
		{http.MethodGet, "/api/local/file?mount=Drive&path=movie.mp4"},
		{http.MethodGet, "/api/local/hls/index.m3u8?mount=Drive&path=movie.mp4"},
		{http.MethodGet, "/api/local/hls/seg?seg=seg_00000.ts&playback=viewer-a"},
		{http.MethodGet, "/api/local/hls/seg?seg=seg_00000.ts"},
		{http.MethodPost, "/api/local/file?mount=Drive&path=movie.mp4"},
	} {
		w := playbackRequest(t, r, access, request.method, request.path)
		if w.Body.String() != "from-primary" {
			t.Fatalf("flag-off %s %s returned %d %q", request.method, request.path, w.Code, w.Body.String())
		}
	}
	if len(*seen) != 5 {
		t.Fatalf("primary saw %d requests, want 5: %v", len(*seen), *seen)
	}
}

func TestEdgePlaybackFlagOnRoutesOnlyConfiguredReadsAndFailsClosed(t *testing.T) {
	mounts := []config.ExternalMount{{Name: "Drive", Path: t.TempDir(), PlaybackLibraryID: "main-library"}}
	r, manager, seen, closePrimary := edgePlaybackTestRouter(t, true, mounts)
	defer closePrimary()
	access, _, err := manager.SignAccess(&auth.User{ID: 9, Username: "viewer", Role: auth.RoleUser})
	if err != nil {
		t.Fatal(err)
	}
	assertEdgePlaybackAuth(t, r, manager, access)
	assertConfiguredPlaybackReadsFailClosed(t, r, access)
	assertMissingSegmentContextHandling(t, r, access)
	assertNonSelectedReadsAndMutationsRelay(t, r, access)
	if len(*seen) != 3 {
		t.Fatalf("primary saw %d requests, want only non-library/read-route/mutation requests: %v", len(*seen), *seen)
	}
}

func assertEdgePlaybackAuth(t *testing.T, r http.Handler, manager *auth.TokenManager, access string) {
	t.Helper()
	unauthenticated := playbackRequest(t, r, "", http.MethodGet, "/api/local/file?mount=Drive&path=movie.mp4")
	if unauthenticated.Code != http.StatusUnauthorized {
		t.Fatalf("unauthenticated selected read status=%d want 401", unauthenticated.Code)
	}
	mediaToken, _, err := manager.SignMedia(&auth.User{ID: 9, Username: "viewer", Role: auth.RoleUser})
	if err != nil {
		t.Fatal(err)
	}
	mediaRead := playbackRequest(t, r, "", http.MethodGet, "/api/local/file?mount=Drive&path=movie.mp4&token="+mediaToken)
	if mediaRead.Code != http.StatusServiceUnavailable {
		t.Fatalf("media-token read status=%d want guarded 503", mediaRead.Code)
	}
	mediaMutation := playbackRequest(t, r, "", http.MethodPost, "/api/local/file?mount=Drive&path=movie.mp4&token="+mediaToken)
	if mediaMutation.Code != http.StatusUnauthorized {
		t.Fatalf("media-token mutation status=%d want 401", mediaMutation.Code)
	}
}

func assertConfiguredPlaybackReadsFailClosed(t *testing.T, r http.Handler, access string) {
	t.Helper()
	for _, request := range []struct{ method, path string }{
		{http.MethodGet, "/api/local/file?mount=Drive&path=movie.mp4"},
		{http.MethodHead, "/api/local/file?mount=Drive&path=movie.mp4"},
		{http.MethodGet, "/api/local/hls/index.m3u8?mount=Drive&path=movie.mp4"},
		{http.MethodGet, "/api/local/hls/seg?mount=Drive&path=movie.mp4&seg=seg_00000.ts"},
	} {
		w := playbackRequest(t, r, access, request.method, request.path)
		if w.Code != http.StatusServiceUnavailable || !strings.Contains(w.Body.String(), "drive unavailable on this server") {
			t.Fatalf("eligible read %s %s status=%d body=%q, want fail-closed 503", request.method, request.path, w.Code, w.Body.String())
		}
	}
}

func assertMissingSegmentContextHandling(t *testing.T, r http.Handler, access string) {
	t.Helper()
	for _, target := range []string{
		"/api/local/hls/seg?seg=seg_00000.ts&playback=viewer-a",
		"/api/local/hls/seg?seg=seg_00000.ts",
	} {
		missing := playbackRequest(t, r, access, http.MethodGet, target)
		if missing.Code != http.StatusServiceUnavailable || !strings.Contains(missing.Body.String(), "segment source context unavailable") {
			t.Fatalf("HLS segment without source context %s status=%d body=%q, want fail-closed 503", target, missing.Code, missing.Body.String())
		}
	}
}

func assertNonSelectedReadsAndMutationsRelay(t *testing.T, r http.Handler, access string) {
	t.Helper()
	for _, request := range []struct{ method, path string }{
		{http.MethodGet, "/api/local/file?mount=Other&path=movie.mp4"},
		{http.MethodGet, "/api/local/duplicates?mount=Drive"},
		{http.MethodPost, "/api/local/file?mount=Drive&path=movie.mp4"},
	} {
		w := playbackRequest(t, r, access, request.method, request.path)
		if w.Body.String() != "from-primary" {
			t.Fatalf("non-eligible %s %s returned %d %q, want legacy relay", request.method, request.path, w.Code, w.Body.String())
		}
	}
}

func TestEdgePlaybackRejectsAmbiguousConfiguredMountAlias(t *testing.T) {
	mounts := []config.ExternalMount{
		{Name: "Drive", Path: t.TempDir(), PlaybackLibraryID: "library-a"},
		{Name: "Drive", Path: t.TempDir(), PlaybackLibraryID: "library-b"},
	}
	r, manager, seen, closePrimary := edgePlaybackTestRouter(t, true, mounts)
	defer closePrimary()
	access, _, err := manager.SignAccess(&auth.User{ID: 9, Username: "viewer", Role: auth.RoleUser})
	if err != nil {
		t.Fatal(err)
	}
	w := playbackRequest(t, r, access, http.MethodGet, "/api/local/file?mount=Drive&path=movie.mp4")
	if w.Code != http.StatusServiceUnavailable {
		t.Fatalf("ambiguous alias status=%d body=%q, want 503", w.Code, w.Body.String())
	}
	if len(*seen) != 0 {
		t.Fatalf("ambiguous alias unexpectedly relayed to primary: %v", *seen)
	}
}
