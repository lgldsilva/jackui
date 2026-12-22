package main

import (
	"bytes"
	"encoding/base64"
	"io"
	"log"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"testing/fstest"
	"time"

	"github.com/gin-gonic/gin"

	"github.com/lgldsilva/jackui/internal/access"
	"github.com/lgldsilva/jackui/internal/auth"
	"github.com/lgldsilva/jackui/internal/config"
	"github.com/lgldsilva/jackui/internal/downloads"
	"github.com/lgldsilva/jackui/internal/edgeproxy"
	"github.com/lgldsilva/jackui/internal/subtitles"
)

const someHash = "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"

// clientRouter is the production router with auth, pairing, passkeys and the
// Transmission RPC, published at https://publicHost.
func clientRouter(t *testing.T, mutate ...func(*appDeps)) (*gin.Engine, *appDeps) {
	t.Helper()
	gin.SetMode(gin.TestMode)
	t.Setenv("JACKUI_TRANSMISSION_RPC_ENABLED", "1")
	deps := authedDeps(t)
	deps.cfg.BaseURL = "https://" + publicHost
	initPasskeys(deps)
	deps.deviceFlow = auth.NewDeviceFlow()
	deps.deviceLockout = auth.NewLockout(5, time.Minute)
	deps.loginLockout = auth.NewLockout(5, time.Minute)
	deps.access = access.New(deps.db, deps.localBrowser)
	deps.subtitleClient = subtitles.New("", "", "", t.TempDir())
	var err error
	if deps.downloadsStore, err = downloads.New(deps.db); err != nil {
		t.Fatal(err)
	}
	for _, m := range mutate {
		m(deps)
	}
	return setupRouter(deps), deps
}

// The mutation reaches its handler in every one of these: the exact status is
// the handler's own, 403 with the origin error is the middleware's.
func TestClientsKeepSendingMutations(t *testing.T) {
	r, _ := clientRouter(t)
	h := WithAPIv1Alias(r)
	login := `{"username":"nobody","password":"wrong"}`
	cases := []struct {
		name string
		p    probe
		want int
	}{
		{"electron window", probe{method: "POST", host: "localhost:41234", path: "/api/auth/login", body: login,
			headers: map[string]string{"Origin": "http://localhost:41234", "Sec-Fetch-Site": "same-origin"}}, 401},
		{"vite dev proxy", probe{method: "POST", host: "localhost:8989", path: "/api/auth/login", body: login,
			headers: map[string]string{"Origin": "http://localhost:5173", "Sec-Fetch-Site": "same-origin"}}, 401},
		{"plain-http proxy that strips the port", probe{method: "POST", host: "nas.lan", path: "/api/auth/login", body: login,
			headers: map[string]string{"Origin": "http://nas.lan:8080"}}, 401},
		{"vite dev server on the LAN", probe{method: "POST", host: "192.168.1.5:5173", path: "/api/auth/login", body: login,
			headers: map[string]string{"Origin": "http://192.168.1.5:5173"}}, 401},
		{"playwright", probe{method: "POST", host: "127.0.0.1:18989", path: "/api/auth/login", body: login,
			headers: map[string]string{"Origin": "http://127.0.0.1:18989"}}, 401},
		{"tv starts pairing", probe{method: "POST", host: publicHost, path: "/api/v1/auth/device/start",
			body: `{"deviceId":"tv-1","deviceName":"TV"}`}, 200},
		{"phone approves pairing", probe{method: "POST", host: publicHost, path: "/api/auth/device/approve", body: `{}`,
			headers: map[string]string{"Origin": "https://" + publicHost}}, 401},
		{"passkey behind a proxy that rewrites Host", probe{method: "POST", host: "jackui:8989", path: "/api/auth/passkey/login/begin",
			body: `{"username":"nobody"}`, headers: map[string]string{"Origin": "https://" + publicHost}}, 401},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			w := tc.p.serve(h)
			if strings.Contains(w.Body.String(), "cross-origin") || w.Code != tc.want {
				t.Fatalf("status = %d %s, want %d", w.Code, w.Body, tc.want)
			}
		})
	}
}

// Sonarr/Radarr: no Origin, and the 409 handshake is untouched.
func TestTransmissionRPCHandshakeSurvives(t *testing.T) {
	r, _ := clientRouter(t)
	for _, m := range []string{http.MethodGet, http.MethodPost} {
		w := probe{method: m, host: "jackui:8989", path: "/transmission/rpc", body: `{"method":"session-get"}`}.serve(r)
		if w.Code != http.StatusConflict || w.Header().Get("X-Transmission-Session-Id") == "" {
			t.Errorf("%s = %d %v, want 409 with a session id", m, w.Code, w.Header())
		}
	}
	w := probe{method: http.MethodPost, host: "jackui:8989", path: "/transmission/rpc", body: `{"method":"session-get"}`,
		headers: map[string]string{"Origin": foreignOrigin}}.serve(r)
	if w.Code != http.StatusForbidden || w.Header().Get("X-Transmission-Session-Id") != "" {
		t.Errorf("web page = %d %v, want 403 and no session id", w.Code, w.Header())
	}
}

// A listed web frontend completes the RPC handshake as a browser would: the
// preflight must admit the session header and the 409 must let it be read.
func TestListedFrontendCompletesTheRPCHandshake(t *testing.T) {
	const session = "X-Transmission-Session-Id"
	r, deps := clientRouter(t, func(d *appDeps) { d.cfg.Web.AllowedOrigins = []string{"https://rpc-ui.example"} })
	if _, err := deps.authStore.CreateUser(t.Context(), "bob", "pw-123456789", auth.RoleUser); err != nil {
		t.Fatal(err)
	}
	pre := probe{method: http.MethodOptions, host: publicHost, path: "/transmission/rpc", headers: map[string]string{
		"Origin": "https://rpc-ui.example", "Access-Control-Request-Method": "POST"}}.serve(r)
	granted := strings.ToLower(pre.Header().Get("Access-Control-Allow-Headers"))
	if pre.Code != http.StatusNoContent || !strings.Contains(granted, strings.ToLower(session)) || !strings.Contains(granted, "authorization") {
		t.Fatalf("preflight = %d %q", pre.Code, granted)
	}
	call := func(id string) *httptest.ResponseRecorder {
		return probe{method: http.MethodPost, host: publicHost, path: "/transmission/rpc", body: `{"method":"session-get"}`, headers: map[string]string{
			"Origin": "https://rpc-ui.example", "Authorization": "Basic " + base64.StdEncoding.EncodeToString([]byte("bob:pw-123456789")), session: id}}.serve(r)
	}
	first := call("")
	if first.Code != http.StatusConflict || !strings.Contains(strings.ToLower(first.Header().Get("Access-Control-Expose-Headers")), strings.ToLower(session)) {
		t.Fatalf("handshake = %d, exposed %q", first.Code, first.Header().Get("Access-Control-Expose-Headers"))
	}
	if w := call(first.Header().Get(session)); w.Code != http.StatusOK || w.Header().Get("Access-Control-Allow-Origin") != "https://rpc-ui.example" {
		t.Fatalf("second call = %d %v", w.Code, w.Header())
	}
}

// A Cast receiver loads playlists, segments and subtitles through CORS from an
// origin of its own; Safari and AirPlay send no Origin at all.
func TestReceiversLoadMediaWithToken(t *testing.T) {
	r, deps := clientRouter(t)
	token, _, err := deps.tokenMgr.SignMedia(&auth.User{ID: 1, Username: "u", Role: auth.RoleUser})
	if err != nil {
		t.Fatal(err)
	}
	paths := []string{
		"/api/stream/hls/" + someHash + "/0/index.m3u8", "/api/stream/hls/" + someHash + "/0/seg_00000.ts",
		"/api/stream/subtrack/" + someHash + "/0/1", "/api/subtitles/download/1", "/api/local/hls/index.m3u8",
		"/api/local/subtrack", "/api/shares/1/media",
	}
	for _, path := range paths {
		for _, origin := range []string{"https://www.gstatic.com", "https://custom-receiver.example"} {
			pre := probe{method: http.MethodOptions, host: publicHost, path: path + "?token=" + token, headers: map[string]string{
				"Origin": origin, "Access-Control-Request-Method": "GET", "Access-Control-Request-Headers": "range"}}.serve(r)
			if pre.Code != http.StatusNoContent || pre.Header().Get("Access-Control-Allow-Origin") != "*" {
				t.Errorf("preflight %s from %s = %d %v", path, origin, pre.Code, pre.Header())
			}
		}
	}
	// Past the middleware the request still authenticates by token alone.
	const active = "/api/stream/active"
	for origin, acao := range map[string]string{"https://www.gstatic.com": "*", "": ""} {
		w := probe{method: http.MethodGet, host: publicHost, path: active + "?token=" + token, headers: map[string]string{"Origin": origin}}.serve(r)
		if w.Code != http.StatusOK || w.Header().Get("Access-Control-Allow-Origin") != acao {
			t.Errorf("GET from %q = %d ACAO %q, want 200 %q", origin, w.Code, w.Header().Get("Access-Control-Allow-Origin"), acao)
		}
	}
}

// The PDF/EPUB viewers and any page of the app itself keep framing it, and
// the SPA, its manifest and its service worker keep their content types.
func TestAppShellAndServiceWorker(t *testing.T) {
	r, _ := clientRouter(t)
	dist := fstest.MapFS{"index.html": {Data: []byte("<!doctype html>")}, "sw.js": {Data: []byte("self.x=1")}, "manifest.webmanifest": {Data: []byte("{}")}}
	r.NoRoute(spaFallback(dist, http.FileServer(http.FS(dist))))
	for path, ct := range map[string]string{"/shared": "text/html", "/link?code=X": "text/html", "/sw.js": "javascript", "/manifest.webmanifest": ""} {
		w := probe{method: http.MethodGet, host: publicHost, path: path}.serve(r)
		if w.Code != http.StatusOK || !strings.Contains(w.Header().Get("Content-Type"), ct) {
			t.Errorf("%s = %d %q", path, w.Code, w.Header().Get("Content-Type"))
		}
		if w.Header().Get("X-Frame-Options") != "SAMEORIGIN" {
			t.Errorf("%s: X-Frame-Options = %q", path, w.Header().Get("X-Frame-Options"))
		}
	}
}

func TestWebSettingsReachTheRouter(t *testing.T) {
	r, _ := clientRouter(t, func(d *appDeps) {
		d.cfg.Web = config.WebConfig{AllowedOrigins: []string{"https://listed.example"}, FrameAncestors: []string{"https://dash.example"}}
	})
	post := func(headers map[string]string) *httptest.ResponseRecorder {
		return probe{method: http.MethodPost, host: "jackui:8989", path: "/api/auth/logout", headers: headers}.serve(r)
	}
	listed := post(map[string]string{"Origin": "https://listed.example"})
	if listed.Code == http.StatusForbidden || listed.Header().Get("Access-Control-Allow-Origin") != "https://listed.example" {
		t.Errorf("listed origin = %d %v", listed.Code, listed.Header())
	}
	if got := listed.Header().Get("Content-Security-Policy"); got != "frame-ancestors 'self' https://dash.example" {
		t.Errorf("CSP = %q", got)
	}
	if w := post(map[string]string{"Origin": "https://alias.example", "X-Forwarded-Host": "alias.example"}); w.Code == http.StatusForbidden {
		t.Error("the host a proxy forwards must count")
	}
	off, _ := clientRouter(t, func(d *appDeps) { d.cfg.Web.OriginCheckOff = true })
	w := probe{method: http.MethodPost, path: "/api/auth/logout", headers: map[string]string{"Origin": foreignOrigin}}.serve(off)
	if w.Code == http.StatusForbidden {
		t.Error("JACKUI_ORIGIN_CHECK=off must accept it")
	}

	var logged bytes.Buffer
	prev := log.Writer()
	log.SetOutput(&logged)
	defer log.SetOutput(prev)
	hosts := setupRouter(&appDeps{cfg: &config.Config{Web: config.WebConfig{AllowedHosts: []string{publicHost}}}})
	for _, host := range []string{publicHost, "rebound.example"} {
		if w := (probe{method: http.MethodGet, host: host, path: "/api/auth/config"}).serve(hosts); w.Code != http.StatusOK {
			t.Errorf("host %s = %d, want 200", host, w.Code)
		}
	}
	if out := logged.String(); !strings.Contains(out, "rebound.example") || strings.Contains(out, `"`+publicHost) {
		t.Errorf("unknown host report = %q", out)
	}
}

// Browser -> edge -> primary with two real routers: the primary runs under
// another host name and still accepts what the edge has checked.
func TestEdgeRelayToPrimary(t *testing.T) {
	gin.SetMode(gin.TestMode)
	primaryRouter := setupRouter(routerDeps(t, config.NodeConfig{}))
	hits := 0
	primaryRouter.POST("/api/downloads/batch", func(c *gin.Context) { hits++; c.String(http.StatusOK, "primary") })
	primary := httptest.NewServer(primaryRouter)
	defer primary.Close()
	edgeDeps := routerDeps(t, config.NodeConfig{Role: config.NodeRoleEdge, PrimaryURL: primary.URL})
	edgeDeps.cfg.Web.AllowedOrigins = []string{"https://listed.example"}
	edge := httptest.NewServer(setupRouter(edgeDeps))
	defer edge.Close()

	send := func(base, origin string, relayed bool) *http.Response {
		t.Helper()
		req, err := http.NewRequestWithContext(t.Context(), http.MethodPost, base+"/api/downloads/batch", strings.NewReader("{}"))
		if err != nil {
			t.Fatal(err)
		}
		req.Header.Set("Origin", origin)
		if relayed {
			req.Header.Set(edgeproxy.HeaderForwardedBy, "1")
		}
		resp, err := (&http.Client{Timeout: 10 * time.Second}).Do(req)
		if err != nil {
			t.Fatal(err)
		}
		_, _ = io.Copy(io.Discard, resp.Body)
		_ = resp.Body.Close()
		return resp
	}
	if resp := send(edge.URL, edge.URL, false); resp.StatusCode != http.StatusOK || hits != 1 {
		t.Fatalf("same-origin through the edge = %d (hits %d)", resp.StatusCode, hits)
	}
	if resp := send(edge.URL, "https://listed.example", false); resp.StatusCode != http.StatusOK || len(resp.Header.Values("Access-Control-Allow-Origin")) != 1 {
		t.Fatalf("listed origin through the edge = %d %v, want one ACAO", resp.StatusCode, resp.Header)
	}
	if resp := send(edge.URL, edge.URL, false); len(resp.Header.Values("X-Frame-Options")) != 1 || len(resp.Header.Values("Content-Security-Policy")) != 1 {
		t.Fatalf("framing headers of both nodes: %v", resp.Header)
	}
	if resp := send(edge.URL, foreignOrigin, false); resp.StatusCode != http.StatusForbidden || hits != 3 {
		t.Fatalf("foreign origin through the edge = %d (hits %d)", resp.StatusCode, hits)
	}
	// An edge still on a release that forwards Origin keeps working.
	if resp := send(primary.URL, "https://edge.example", true); resp.StatusCode != http.StatusOK {
		t.Fatalf("relay carrying Origin = %d, want 200", resp.StatusCode)
	}
}
