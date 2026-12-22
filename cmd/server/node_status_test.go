package main

import (
	"net/http"
	"net/http/httptest"
	"regexp"
	"strings"
	"testing"

	"github.com/gin-gonic/gin"

	"github.com/lgldsilva/jackui/internal/auth"
	"github.com/lgldsilva/jackui/internal/config"
	"github.com/lgldsilva/jackui/internal/streamer"
)

const nodeStatusPath = "/api/downloads/node-status"

func nodeStatusRouter(t *testing.T, st config.StreamConfig, dataDir string) *gin.Engine {
	t.Helper()
	gin.SetMode(gin.TestMode)
	deps := &appDeps{cfg: &config.Config{Stream: st}, streamSrv: streamer.NewForTesting()}
	deps.streamCfg.DataDir = dataDir
	r := gin.New()
	registerNodeStatus(r.Group("/api"), deps)
	return r
}

func TestNodeStatusForEveryRole(t *testing.T) {
	vpn := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { _, _ = w.Write([]byte(`{"port":54321}`)) }))
	defer vpn.Close()
	t.Setenv("JACKUI_GLUETUN_CONTROL_URL", vpn.URL)
	want := `{"freeBytes":null,"dhtNodes":null,"port":"unreachable","session":{"down":0,"up":0},"limits":{"down":0,"up":0}}`
	for _, role := range []auth.Role{auth.RoleGuest, auth.RoleUser, auth.RoleAdmin} {
		got := doReq(streamRoleRouter(t, role), http.MethodGet, nodeStatusPath, "")
		if got.Code != http.StatusOK || got.Body.String() != want {
			t.Errorf("%s got %d %s", role, got.Code, got.Body.String())
		}
		if got.Header().Get("Cache-Control") != "no-store" {
			t.Errorf("%s: cacheable answer", role)
		}
	}
}

func TestNodeStatusDiskAndLimits(t *testing.T) {
	t.Setenv("JACKUI_GLUETUN_CONTROL_URL", "")
	dir := t.TempDir()
	st := config.StreamConfig{MaxDownloadRate: 1000, MaxUploadRate: 200}
	free := regexp.MustCompile(`"freeBytes":[1-9]`)
	body := doReq(nodeStatusRouter(t, st, dir), http.MethodGet, nodeStatusPath, "").Body.String()
	if !free.MatchString(body) || !strings.Contains(body, `"limits":{"down":1000,"up":200}`) {
		t.Errorf("piece cache as the download disk: %s", body)
	}
	if strings.Contains(body, dir) {
		t.Errorf("path in the answer: %s", body)
	}
	st.DownloadDir = dir
	body = doReq(nodeStatusRouter(t, st, ""), http.MethodGet, nodeStatusPath, "").Body.String()
	if !free.MatchString(body) {
		t.Errorf("configured download directory: %s", body)
	}
}

func TestNodeStatusOnTheEdgeIsLeftToTheRelay(t *testing.T) {
	deps := &appDeps{cfg: &config.Config{Node: config.NodeConfig{Role: config.NodeRoleEdge}}, streamSrv: streamer.NewForTesting()}
	r := gin.New()
	registerNodeStatus(r.Group("/api"), deps)
	if n := len(r.Routes()); n != 0 {
		t.Errorf("%d routes registered over the relay", n)
	}
}
