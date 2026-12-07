package main

import (
	"bufio"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/gin-gonic/gin"

	"github.com/lgldsilva/jackui/internal/auth"
	"github.com/lgldsilva/jackui/internal/config"
	"github.com/lgldsilva/jackui/internal/dbtest"
	"github.com/lgldsilva/jackui/internal/mailer"
	"github.com/lgldsilva/jackui/internal/streamer"
	"github.com/lgldsilva/jackui/internal/transcode"
	"github.com/lgldsilva/jackui/internal/transfer"
)

func routerDeps(t *testing.T, node config.NodeConfig) *appDeps {
	t.Helper()
	mgr, err := transcode.NewHLSManager(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(mgr.Stop)
	return &appDeps{
		cfg:             &config.Config{Node: node},
		streamSrv:       streamer.NewForTesting(),
		hlsMgr:          mgr,
		mlr:             mailer.New(config.SMTPConfig{}),
		transferTracker: transfer.New(1),
		restart:         make(chan struct{}, 1),
	}
}

// The full edge router must build without a gin route-tree conflict (that would
// only surface as a boot panic) and relay download/local/transfer routes to the
// primary while keeping streaming local.
func TestEdgeRouterRelaysToPrimary(t *testing.T) {
	gin.SetMode(gin.TestMode)
	var seen []string
	primary := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		seen = append(seen, r.Method+" "+r.URL.RequestURI())
		_, _ = io.WriteString(w, "from-primary")
	}))
	defer primary.Close()

	r := setupRouter(routerDeps(t, config.NodeConfig{Role: config.NodeRoleEdge, PrimaryURL: primary.URL}))

	relayed := []struct{ method, path string }{
		{http.MethodGet, "/api/downloads"},
		{http.MethodPost, "/api/downloads/batch"},
		{http.MethodGet, "/api/downloads/destinations"},
		{http.MethodPut, "/api/downloads/settings"},
		{http.MethodGet, "/api/transfers"},
		{http.MethodGet, "/api/events"},
		{http.MethodGet, "/api/promote/destinations"},
		{http.MethodGet, "/api/local/list?mount=m&path=p"},
		{http.MethodGet, "/api/local/hls/index.m3u8?mount=m&path=p"},
		{http.MethodGet, "/api/stream/art/aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa?token=t"},
		{http.MethodPost, "/api/stream/art/aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa/resolve?file=0"},
		{http.MethodPost, "/api/stream/art/resolve/batch"},
		// Previews of a local-mount file resolve on the primary's disks.
		{http.MethodGet, "/api/preview/comic?mount=m&path=p"},
		{http.MethodGet, "/api/preview/epub/res?mount=m&path=p&href=x"},
	}
	for _, rq := range relayed {
		w := httptest.NewRecorder()
		r.ServeHTTP(w, httptest.NewRequest(rq.method, rq.path, nil))
		if w.Body.String() != "from-primary" {
			t.Errorf("%s %s not relayed: %d %q", rq.method, rq.path, w.Code, w.Body.String())
		}
	}
	if len(seen) != len(relayed) {
		t.Fatalf("primary saw %d requests, want %d: %v", len(seen), len(relayed), seen)
	}

	// Reads/mutations against primary-owned mounts are relayed regardless of
	// method; torrent previews and stream status remain node-local. This is a
	// characterization contract, not an endorsement of any new Drive behavior.
	localMutations := []struct{ method, path string }{
		{http.MethodPost, "/api/local/move"},
		{http.MethodDelete, "/api/local/file?mount=m&path=p"},
		{http.MethodPost, "/api/local/upload?mount=m&path=p"},
	}
	for _, rq := range localMutations {
		w := httptest.NewRecorder()
		r.ServeHTTP(w, httptest.NewRequest(rq.method, rq.path, nil))
		if w.Body.String() != "from-primary" {
			t.Errorf("%s %s not relayed: %d %q", rq.method, rq.path, w.Code, w.Body.String())
		}
	}
	if len(seen) != len(relayed)+len(localMutations) {
		t.Fatalf("local mutations not relayed: %v", seen)
	}
	for i, rq := range localMutations {
		if got, want := seen[len(relayed)+i], rq.method+" "+rq.path; got != want {
			t.Errorf("primary request[%d] = %q, want %q", i, got, want)
		}
	}

	// Streaming, and previews of a torrent file, stay on the edge.
	for _, p := range []string{"/api/stream/active", "/api/preview/comic?hash=aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa&idx=0"} {
		w := httptest.NewRecorder()
		r.ServeHTTP(w, httptest.NewRequest(http.MethodGet, p, nil))
		if w.Body.String() == "from-primary" {
			t.Fatalf("%s must be served by the edge itself", p)
		}
	}
	if len(seen) != len(relayed)+3 {
		t.Fatalf("stream route reached the primary: %v", seen)
	}
}

func TestPrimaryRouterBuildsAndKeepsLocalRoutes(t *testing.T) {
	gin.SetMode(gin.TestMode)
	r := setupRouter(routerDeps(t, config.NodeConfig{}))
	want := map[string]bool{"/api/stream/art/:hash": false, "/api/transfers": false, "/api/local/list": false, "/api/local/hls/index.m3u8": false, "/api/lyrics": false}
	for _, ri := range r.Routes() {
		if _, ok := want[ri.Path]; ok {
			want[ri.Path] = true
		}
		if ri.Path == "/api/local/*path" {
			t.Fatal("primary must not register the edge relay")
		}
	}
	for p, ok := range want {
		if !ok {
			t.Errorf("primary router lost %s", p)
		}
	}
}

// Device pairing keeps its pending codes in memory: the TV (start/token) and the
// approving phone (pending/approve) must meet on ONE process, so an edge relays
// those four to the primary. Session/profiles only read the DB and stay local.
func TestEdgeRelaysDevicePairing(t *testing.T) {
	gin.SetMode(gin.TestMode)
	var seen []string
	primary := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		seen = append(seen, r.Method+" "+r.URL.Path)
		_, _ = io.WriteString(w, "from-primary")
	}))
	defer primary.Close()

	deps := routerDeps(t, config.NodeConfig{Role: config.NodeRoleEdge, PrimaryURL: primary.URL})
	store, err := auth.New(dbtest.NewDB(t))
	if err != nil {
		t.Fatal(err)
	}
	deps.authStore = store
	deps.tokenMgr = auth.NewTokenManager([]byte("test-secret-key-32-bytes-long!!"), time.Minute)
	deps.deviceFlow = auth.NewDeviceFlow()
	r := setupRouter(deps)

	access, _, err := deps.tokenMgr.SignAccess(&auth.User{ID: 1, Username: "u", Role: auth.RoleUser})
	if err != nil {
		t.Fatal(err)
	}
	for _, rq := range []struct{ method, path string }{
		{http.MethodPost, "/api/auth/device/start"},
		{http.MethodPost, "/api/auth/device/token"},
		{http.MethodGet, "/api/auth/device/pending?code=ABCD"},
		{http.MethodPost, "/api/auth/device/approve"},
	} {
		w := httptest.NewRecorder()
		req := httptest.NewRequest(rq.method, rq.path, nil)
		req.Header.Set("Authorization", "Bearer "+access)
		r.ServeHTTP(w, req)
		if w.Body.String() != "from-primary" {
			t.Errorf("%s %s not relayed: %d %q", rq.method, rq.path, w.Code, w.Body.String())
		}
	}
	w := httptest.NewRecorder()
	r.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/api/auth/device/profiles", nil))
	if w.Body.String() == "from-primary" {
		t.Fatal("/api/auth/device/profiles reads the shared DB and must stay local")
	}
	if len(seen) != 4 {
		t.Fatalf("primary saw %v, want the 4 pairing calls", seen)
	}
}

func TestEdgeRelayKeepsAuthBoundaryForLocalReadsAndMutations(t *testing.T) {
	gin.SetMode(gin.TestMode)
	seen := 0
	primary := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		seen++
		w.WriteHeader(http.StatusNoContent)
	}))
	defer primary.Close()

	deps := routerDeps(t, config.NodeConfig{Role: config.NodeRoleEdge, PrimaryURL: primary.URL})
	store, err := auth.New(dbtest.NewDB(t))
	if err != nil {
		t.Fatal(err)
	}
	deps.authStore = store
	deps.tokenMgr = auth.NewTokenManager([]byte("test-secret-key-32-bytes-long!!"), time.Minute)
	r := setupRouter(deps)

	for _, rq := range []struct{ method, path string }{
		{http.MethodGet, "/api/local/list?mount=m"},
		{http.MethodDelete, "/api/local/file?mount=m&path=file"},
	} {
		w := httptest.NewRecorder()
		r.ServeHTTP(w, httptest.NewRequest(rq.method, rq.path, nil))
		if w.Code != http.StatusUnauthorized {
			t.Errorf("unauthenticated %s %s status %d, want 401", rq.method, rq.path, w.Code)
		}
	}
	if seen != 0 {
		t.Fatalf("unauthenticated requests reached primary %d times", seen)
	}
}

func TestEdgeMediaTokenCanRelayReadsButNotMutations(t *testing.T) {
	gin.SetMode(gin.TestMode)
	seen := make(chan string, 2)
	primary := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		seen <- r.Method + " " + r.URL.Path
		w.WriteHeader(http.StatusNoContent)
	}))
	defer primary.Close()

	manager := auth.NewTokenManager([]byte("test-secret-key-32-bytes-long!!"), time.Minute)
	media, _, err := manager.SignMedia(&auth.User{ID: 7, Username: "viewer", Role: auth.RoleUser})
	if err != nil {
		t.Fatal(err)
	}
	deps := routerDeps(t, config.NodeConfig{Role: config.NodeRoleEdge, PrimaryURL: primary.URL})
	deps.tokenMgr = manager
	r := setupRouter(deps)

	read := httptest.NewRecorder()
	r.ServeHTTP(read, httptest.NewRequest(http.MethodGet, "/api/local/file?mount=m&path=movie.mp4&token="+media, nil))
	if read.Code != http.StatusNoContent {
		t.Fatalf("media-token GET status %d, want 204", read.Code)
	}
	if got := <-seen; got != "GET /api/local/file" {
		t.Fatalf("primary received %q", got)
	}

	for _, method := range []string{http.MethodPost, http.MethodDelete} {
		w := httptest.NewRecorder()
		r.ServeHTTP(w, httptest.NewRequest(method, "/api/local/file?mount=m&path=movie.mp4&token="+media, nil))
		if w.Code != http.StatusUnauthorized {
			t.Errorf("media-token %s status %d, want 401", method, w.Code)
		}
	}
	select {
	case got := <-seen:
		t.Fatalf("mutation reached primary: %q", got)
	default:
	}
}

func TestEdgeRelaysEventStreamWithoutBuffering(t *testing.T) {
	gin.SetMode(gin.TestMode)
	release := make(chan struct{})
	manager := auth.NewTokenManager([]byte("test-secret-key-32-bytes-long!!"), time.Minute)
	access, _, err := manager.SignAccess(&auth.User{ID: 1, Username: "u", Role: auth.RoleUser})
	if err != nil {
		t.Fatal(err)
	}
	primary := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer "+access {
			t.Errorf("authorization not forwarded")
		}
		w.Header().Set("Content-Type", "text/event-stream")
		w.Header().Set("Cache-Control", "no-cache")
		w.Header().Set("X-Test-Relay", "present")
		_, _ = io.WriteString(w, "event: transfers\n\n")
		w.(http.Flusher).Flush()
		<-release
	}))
	defer primary.Close()
	deps := routerDeps(t, config.NodeConfig{Role: config.NodeRoleEdge, PrimaryURL: primary.URL})
	deps.tokenMgr = manager
	edge := httptest.NewServer(setupRouter(deps))
	defer edge.Close()
	defer close(release)
	client := &http.Client{Timeout: 3 * time.Second}
	for _, token := range []string{"", "Bearer invalid"} {
		invalid, _ := http.NewRequest(http.MethodGet, edge.URL+"/api/events", nil)
		if token != "" {
			invalid.Header.Set("Authorization", token)
		}
		res, err := client.Do(invalid)
		if err != nil {
			t.Fatal(err)
		}
		res.Body.Close()
		if res.StatusCode != http.StatusUnauthorized {
			t.Fatalf("unauthorized status %d", res.StatusCode)
		}
	}
	req, _ := http.NewRequest(http.MethodGet, edge.URL+"/api/events", nil)
	req.Header.Set("Authorization", "Bearer "+access)
	res, err := client.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer res.Body.Close()
	if !strings.HasPrefix(res.Header.Get("Content-Type"), "text/event-stream") {
		t.Fatalf("content type %q", res.Header.Get("Content-Type"))
	}
	if res.StatusCode != http.StatusOK || res.Header.Get("Cache-Control") != "no-cache" || res.Header.Get("X-Test-Relay") != "present" {
		t.Fatalf("status/headers: %d %v", res.StatusCode, res.Header)
	}
	line, err := bufio.NewReader(res.Body).ReadString('\n')
	if err != nil || line != "event: transfers\n" {
		t.Fatalf("frame: %q %v", line, err)
	}
}
