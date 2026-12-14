package main

import (
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/gin-gonic/gin"

	"github.com/lgldsilva/jackui/internal/access"
	"github.com/lgldsilva/jackui/internal/auth"
	"github.com/lgldsilva/jackui/internal/config"
	"github.com/lgldsilva/jackui/internal/downloads"
	"github.com/lgldsilva/jackui/internal/history"
	"github.com/lgldsilva/jackui/internal/library"
	"github.com/lgldsilva/jackui/internal/mailer"
	"github.com/lgldsilva/jackui/internal/playlists"
	"github.com/lgldsilva/jackui/internal/streamer"
	"github.com/lgldsilva/jackui/internal/subtitles"
	"github.com/lgldsilva/jackui/internal/transcode"
	"github.com/lgldsilva/jackui/internal/watchlist"
)

// Every /api route the server registers must map to an operation: once the
// policy is active an unclassified route is refused, so a new endpoint that
// forgot its classification fails here instead of silently 403ing (or, worse,
// being added to a broad family by accident).
func TestEveryAPIRouteIsClassified(t *testing.T) {
	gin.SetMode(gin.TestMode)
	mgr, err := transcode.NewHLSManager(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(mgr.Stop)
	full := &appDeps{
		cfg: &config.Config{}, mlr: mailer.New(config.SMTPConfig{}), streamSrv: streamer.NewForTesting(), hlsMgr: mgr,
		subtitleClient: subtitles.New("", "", "", t.TempDir()), historyStore: &history.Store{}, libraryStore: &library.Store{},
		downloadsStore: &downloads.Store{}, playlistsStore: &playlists.Store{}, watchlistStore: &watchlist.Store{},
		authStore: &auth.Store{}, access: access.New(nil, nil),
		tokenMgr: auth.NewTokenManager([]byte("test-secret-0123456789abcdef0123"), 15*time.Minute),
	}
	routers := map[string]*gin.Engine{"primary": setupRouter(full)}
	edge := routerDeps(t, config.NodeConfig{Role: config.NodeRoleEdge, PrimaryURL: "http://127.0.0.1:1"})
	edge.access = access.New(nil, nil)
	edge.tokenMgr = full.tokenMgr
	routers["edge"] = setupRouter(edge)
	seen := 0
	for name, r := range routers {
		for _, rt := range r.Routes() {
			// Catch-all relays (edge, registered with Any) are classified on
			// the concrete URL at request time; the primary's routes cover them.
			if !strings.HasPrefix(rt.Path, "/api/") || strings.Contains(rt.Path, "*") ||
				(name == "edge" && rt.Path == "/api/events" && rt.Method != "GET") {
				continue
			}
			seen++
			if key := access.Classify(rt.Method, rt.Path); key == access.Deny {
				t.Errorf("%s: %s %s has no access classification", name, rt.Method, rt.Path)
			}
		}
	}
	if seen < 200 {
		t.Fatalf("only %d routes inspected: router wiring changed?", seen)
	}
	for _, rt := range routers["primary"].Routes() {
		if strings.HasPrefix(rt.Path, "/api/admin/") || strings.HasSuffix(rt.Path, "/:id/permissions") {
			if access.Classify(rt.Method, rt.Path) != access.Admin {
				t.Errorf("%s %s must be admin", rt.Method, rt.Path)
			}
		}
	}
}

// Every route registered on the AdminOnly group must also need the admin
// operation: otherwise an admin whose admin operation is blocked keeps it
// through the token check alone.
func TestAdminOnlyRoutesAreClassifiedAdmin(t *testing.T) {
	re := regexp.MustCompile(`adminAPI\.(GET|POST|PUT|DELETE|PATCH)\("([^"]+)"`)
	files, err := filepath.Glob("*.go")
	if err != nil {
		t.Fatal(err)
	}
	seen := 0
	for _, f := range files {
		if strings.HasSuffix(f, "_test.go") {
			continue
		}
		src, err := os.ReadFile(f)
		if err != nil {
			t.Fatal(err)
		}
		for _, m := range re.FindAllStringSubmatch(string(src), -1) {
			seen++
			if got := access.Classify(m[1], "/api"+m[2]); got != access.Admin {
				t.Errorf("%s: %s /api%s registered behind AdminOnly is classified %q", f, m[1], m[2], got)
			}
		}
	}
	if seen < 20 {
		t.Fatalf("only %d adminAPI registrations found: pattern out of date?", seen)
	}
}
