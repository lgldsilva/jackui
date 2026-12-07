package main

import (
	"context"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/lgldsilva/jackui/internal/auth"
	"github.com/lgldsilva/jackui/internal/config"
	lb "github.com/lgldsilva/jackui/internal/local"
	"github.com/lgldsilva/jackui/internal/localstream"
	"github.com/lgldsilva/jackui/internal/transcode"
)

func TestInitLocalCacheDisabledDoesNotStartCacheWorker(t *testing.T) {
	deps := &appDeps{cfg: &config.Config{External: config.ExternalConfig{DisableLocalCache: true}}}
	initLocalCache(deps)
	if deps.localCache != nil {
		t.Fatal("disabled whole-file prefetch cache was initialized")
	}
	if len(deps.cleanup) != 0 {
		t.Fatalf("disabled cache registered cleanup handlers: %d", len(deps.cleanup))
	}
}

func TestDisabledPrefetchPlaybackAndCacheRoutes(t *testing.T) {
	gin.SetMode(gin.TestMode)
	root, dataDir := t.TempDir(), filepath.Join(t.TempDir(), "stream-data")
	if err := os.MkdirAll(dataDir, 0o755); err != nil {
		t.Fatal(err)
	}
	makeDisposableMP4(t, filepath.Join(root, "clip.mp4"))

	configPath := filepath.Join(t.TempDir(), "config.yaml")
	if err := os.WriteFile(configPath, []byte("external:\n  disable_local_cache: true\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	loaded, err := config.Load(configPath)
	if err != nil {
		t.Fatal(err)
	}
	if !loaded.External.DisableLocalCache {
		t.Fatal("YAML disable_local_cache setting did not load")
	}
	loaded.External.Mounts = []config.ExternalMount{{Name: "Fixture", Path: root}}
	loaded.Stream.DataDir = dataDir
	deps := routerDeps(t, config.NodeConfig{})
	deps.cfg = loaded
	deps.streamCfg.DataDir = dataDir
	deps.localBrowser = lb.NewBrowser(loaded.External.Mounts)
	deps.localStream = localstream.NewRegistry(16)
	t.Cleanup(deps.localStream.Close)
	initLocalCache(deps)
	if deps.localCache != nil {
		t.Fatal("disabled prefetch cache unexpectedly initialized")
	}
	deps.tokenMgr = auth.NewTokenManager([]byte("test-secret-key-32-bytes-long!!"), time.Minute)
	access, _, err := deps.tokenMgr.SignAccess(&auth.User{ID: 7, Username: "viewer", Role: auth.RoleUser})
	if err != nil {
		t.Fatal(err)
	}
	r := setupRouter(deps)

	unauthenticated := serverRequest(t, r, "", http.MethodGet, "/api/local/file?mount=Fixture&path=clip.mp4", nil)
	if unauthenticated.Code != http.StatusUnauthorized {
		t.Fatalf("unauthenticated local file status=%d want 401", unauthenticated.Code)
	}
	assertRangePlayback(t, r, access)
	assertHLSPlayback(t, r, access)
	assertDisabledCacheEndpoints(t, r, access)
	if _, err := os.Stat(filepath.Join(dataDir, "local-cache")); !os.IsNotExist(err) {
		t.Fatalf("disabled cache directory exists or stat failed: %v", err)
	}
}

func makeDisposableMP4(t *testing.T, path string) {
	t.Helper()
	cmd := exec.Command("ffmpeg", "-hide_banner", "-loglevel", "error", "-f", "lavfi", "-i", "color=c=black:s=64x64:r=10", "-t", "2", "-c:v", "mpeg4", "-pix_fmt", "yuv420p", "-movflags", "+faststart", "-y", path)
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("create disposable playback fixture with ffmpeg: %v: %s", err, out)
	}
}

func serverRequest(t *testing.T, r http.Handler, access, method, target string, headers map[string]string) *httptest.ResponseRecorder {
	t.Helper()
	req := httptest.NewRequest(method, target, nil)
	if access != "" {
		req.Header.Set("Authorization", "Bearer "+access)
	}
	for name, value := range headers {
		req.Header.Set(name, value)
	}
	w := httptest.NewRecorder()
	r.ServeHTTP(w, req)
	return w
}

func assertRangePlayback(t *testing.T, r http.Handler, access string) {
	t.Helper()
	w := serverRequest(t, r, access, http.MethodGet, "/api/local/file?mount=Fixture&path=clip.mp4", map[string]string{"Range": "bytes=0-15"})
	if w.Code != http.StatusPartialContent || w.Body.Len() != 16 {
		t.Fatalf("Range playback status=%d bytes=%d, want 206/16", w.Code, w.Body.Len())
	}
}

func assertHLSPlayback(t *testing.T, r http.Handler, access string) {
	t.Helper()
	if _, err := transcode.Probe(context.Background(), true); err != nil {
		t.Fatalf("probe disposable transcode capabilities: %v", err)
	}
	playlist := serverRequest(t, r, access, http.MethodGet, "/api/local/hls/index.m3u8?mount=Fixture&path=clip.mp4", nil)
	if playlist.Code != http.StatusOK || !strings.Contains(playlist.Body.String(), "#EXTM3U") {
		t.Fatalf("HLS playback status=%d body=%q, want 200 playlist", playlist.Code, playlist.Body.String())
	}
	segmentTarget := localHLSSegmentTarget(t, playlist.Body.String())
	segment := serverRequest(t, r, access, http.MethodGet, segmentTarget, nil)
	if segment.Code != http.StatusOK || segment.Body.Len() == 0 {
		t.Fatalf("HLS segment status=%d bytes=%d body=%q", segment.Code, segment.Body.Len(), segment.Body.String())
	}
}

func localHLSSegmentTarget(t *testing.T, playlist string) string {
	t.Helper()
	for _, line := range strings.Split(playlist, "\n") {
		if strings.Contains(line, "/api/local/hls/seg?") {
			parsed, err := url.Parse(line)
			if err != nil {
				t.Fatal(err)
			}
			return parsed.RequestURI()
		}
	}
	t.Fatalf("HLS playlist has no local segment URL: %q", playlist)
	return ""
}

func assertDisabledCacheEndpoints(t *testing.T, r http.Handler, access string) {
	t.Helper()
	for _, target := range []string{
		"/api/local/cache?mount=Fixture&path=clip.mp4",
		"/api/local/cache/folder?mount=Fixture&path=",
	} {
		w := serverRequest(t, r, access, http.MethodPost, target, nil)
		if w.Code != http.StatusServiceUnavailable {
			t.Errorf("disabled cache endpoint %s status=%d want 503 body=%q", target, w.Code, w.Body.String())
		}
	}
}
