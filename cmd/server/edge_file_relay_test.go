package main

import (
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/gin-gonic/gin"

	"github.com/lgldsilva/jackui/internal/access"
	"github.com/lgldsilva/jackui/internal/auth"
	"github.com/lgldsilva/jackui/internal/config"
	"github.com/lgldsilva/jackui/internal/dbtest"
	"github.com/lgldsilva/jackui/internal/downloads"
)

const edgeRelayHash = "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"

// A finished download lives on the primary's disk. Opening it from the file
// list of an edge, which has neither the file nor the torrent, must reach the
// primary with the caller's own credentials and byte range.
func TestEdgeRelaysTorrentFilesItDoesNotHave(t *testing.T) {
	gin.SetMode(gin.TestMode)
	type request struct{ uri, auth, byteRange string }
	var seen []request
	primary := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		seen = append(seen, request{r.URL.RequestURI(), r.Header.Get("Authorization"), r.Header.Get("Range")})
		w.Header().Set("Content-Security-Policy", "sandbox")
		w.WriteHeader(http.StatusPartialContent)
		_, _ = io.WriteString(w, "from-primary")
	}))
	defer primary.Close()

	manager := auth.NewTokenManager([]byte("test-secret-key-32-bytes-long!!"), time.Minute)
	access, _, err := manager.SignAccess(&auth.User{ID: 7, Username: "viewer", Role: auth.RoleUser})
	if err != nil {
		t.Fatal(err)
	}
	deps := routerDeps(t, config.NodeConfig{Role: config.NodeRoleEdge, PrimaryURL: primary.URL})
	deps.tokenMgr = manager
	r := setupRouter(deps)

	paths := []string{
		"/api/stream/" + edgeRelayHash + "/3",
		"/api/stream/" + edgeRelayHash + "/3?download=1",
		"/api/preview/archive?hash=" + edgeRelayHash + "&idx=3",
		"/api/preview/archive/entry?hash=" + edgeRelayHash + "&idx=3&name=a.txt",
		"/api/preview/comic?hash=" + edgeRelayHash + "&idx=3",
		"/api/preview/comic/page?hash=" + edgeRelayHash + "&idx=3&name=1.jpg",
		"/api/preview/epub?hash=" + edgeRelayHash + "&idx=3",
		"/api/preview/epub/chapter?hash=" + edgeRelayHash + "&idx=3&name=c.xhtml",
		"/api/preview/epub/res?hash=" + edgeRelayHash + "&idx=3&name=i.png",
	}
	for _, p := range paths {
		seen = nil
		anonymous := httptest.NewRecorder()
		r.ServeHTTP(anonymous, httptest.NewRequest(http.MethodGet, p, nil))
		if anonymous.Code != http.StatusUnauthorized || len(seen) != 0 {
			t.Errorf("anonymous %s: status %d, primary saw %v; want 401 and nothing", p, anonymous.Code, seen)
		}

		req := httptest.NewRequest(http.MethodGet, p, nil)
		req.Header.Set("Authorization", "Bearer "+access)
		req.Header.Set("Range", "bytes=0-11")
		w := httptest.NewRecorder()
		r.ServeHTTP(w, req)
		if w.Code != http.StatusPartialContent || w.Body.String() != "from-primary" {
			t.Errorf("%s not relayed: %d %q", p, w.Code, w.Body.String())
			continue
		}
		if want := (request{p, "Bearer " + access, "bytes=0-11"}); len(seen) != 1 || seen[0] != want {
			t.Errorf("primary saw %v, want %v", seen, want)
		}
		if got := w.Header().Values("Content-Security-Policy"); len(got) == 0 || got[len(got)-1] != "sandbox" {
			t.Errorf("%s lost the sandbox of the content: %v", p, got)
		}
	}
}

// A malformed request is the edge's to refuse, and the primary's own refusal
// (another user's file, a hidden one) reaches the client unchanged.
func TestEdgeFileRelayKeepsRefusals(t *testing.T) {
	gin.SetMode(gin.TestMode)
	calls := 0
	primary := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		calls++
		w.WriteHeader(http.StatusNotFound)
		_, _ = io.WriteString(w, `{"error":"torrent not active"}`)
	}))
	defer primary.Close()
	r := setupRouter(routerDeps(t, config.NodeConfig{Role: config.NodeRoleEdge, PrimaryURL: primary.URL}))

	for _, tc := range []struct {
		path        string
		code, calls int
	}{
		{"/api/stream/nothex/0", http.StatusBadRequest, 0},
		{"/api/preview/comic?hash=nothex&idx=0", http.StatusBadRequest, 0},
		{"/api/preview/comic?hash=" + edgeRelayHash + "&idx=x", http.StatusBadRequest, 0},
		{"/api/stream/" + edgeRelayHash + "/0", http.StatusNotFound, 1},
		{"/api/preview/comic?hash=" + edgeRelayHash + "&idx=0", http.StatusNotFound, 1},
	} {
		calls = 0
		w := httptest.NewRecorder()
		r.ServeHTTP(w, httptest.NewRequest(http.MethodGet, tc.path, nil))
		if w.Code != tc.code || calls != tc.calls {
			t.Errorf("%s: status %d with %d calls, want %d with %d", tc.path, w.Code, calls, tc.code, tc.calls)
		}
	}
}

// Two real routers: the primary holds a finished download, the edge holds
// nothing. Its owner opens it through the edge; another user gets the same 404
// the primary gives, never the file.
func TestEdgeFileRelayIsScopedToTheOwner(t *testing.T) {
	gin.SetMode(gin.TestMode)
	db := dbtest.NewDB(t)
	users, err := auth.New(db)
	if err != nil {
		t.Fatal(err)
	}
	manager := auth.NewTokenManager([]byte("test-secret-key-32-bytes-long!!"), time.Minute)
	media := func(name string) (int, string) {
		id, err := users.CreateUser(t.Context(), name, "a-long-password-1", auth.RoleUser)
		if err != nil {
			t.Fatal(err)
		}
		token, _, err := manager.SignMedia(&auth.User{ID: id, Username: name, Role: auth.RoleUser})
		if err != nil {
			t.Fatal(err)
		}
		return id, token
	}
	ownerID, owner := media("owner")
	_, other := media("other")

	file := filepath.Join(t.TempDir(), "readme.txt")
	if err := os.WriteFile(file, []byte("hello edge"), 0o600); err != nil {
		t.Fatal(err)
	}
	store, err := downloads.New(db)
	if err != nil {
		t.Fatal(err)
	}
	d, err := store.Create(t.Context(), downloads.Download{UserID: ownerID, InfoHash: edgeRelayHash, FileIndex: 3, Magnet: "m", Name: "readme.txt", FilePath: file})
	if err != nil {
		t.Fatal(err)
	}
	if err := store.SetStatus(t.Context(), ownerID, d.ID, downloads.StatusCompleted); err != nil {
		t.Fatal(err)
	}

	primaryDeps := routerDeps(t, config.NodeConfig{})
	primaryDeps.tokenMgr, primaryDeps.downloadsStore = manager, store
	primary := httptest.NewServer(setupRouter(primaryDeps))
	defer primary.Close()
	edgeDeps := routerDeps(t, config.NodeConfig{Role: config.NodeRoleEdge, PrimaryURL: primary.URL})
	edgeDeps.tokenMgr = manager // no store: both nodes of this test share a disk
	edge := setupRouter(edgeDeps)

	get := func(token string) *httptest.ResponseRecorder {
		req := httptest.NewRequest(http.MethodGet, "/api/stream/"+edgeRelayHash+"/3?token="+token, nil)
		req.Header.Set("Range", "bytes=6-9")
		w := httptest.NewRecorder()
		edge.ServeHTTP(w, req)
		return w
	}
	if w := get(owner); w.Code != http.StatusPartialContent || w.Body.String() != "edge" || w.Header().Get("X-Content-Type-Options") != "nosniff" {
		t.Errorf("owner: %d %q %v, want the range of the file", w.Code, w.Body.String(), w.Header())
	}
	if w := get(other); w.Code != http.StatusNotFound {
		t.Errorf("another user: %d %q, want 404", w.Code, w.Body.String())
	}
}

// What the edge is streaming itself never takes the primary's uplink.
func TestEdgeServesItsActiveTorrents(t *testing.T) {
	gin.SetMode(gin.TestMode)
	calls := 0
	primary := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) { calls++ }))
	defer primary.Close()
	deps := routerDeps(t, config.NodeConfig{Role: config.NodeRoleEdge, PrimaryURL: primary.URL})
	hash, stop := deps.streamSrv.SeedActiveForTesting("pack", time.Now())
	defer stop()
	r := setupRouter(deps)

	req := httptest.NewRequest(http.MethodGet, "/api/stream/"+hash.HexString()+"/0", nil)
	req.Header.Set("If-None-Match", "*") // answers from the headers, without reading pieces
	w := httptest.NewRecorder()
	r.ServeHTTP(w, req)
	if calls != 0 || w.Code != http.StatusNotModified {
		t.Errorf("status %d with %d calls to the primary, want the edge to answer", w.Code, calls)
	}
}

// Without the folder rules wired in, saving would silently skip them.
func TestSavingAFileAsksTheFolderRules(t *testing.T) {
	deps := authedDeps(t)
	if d := fileDownloadDeps(deps); d.Exportable != nil || d.Relay != nil {
		t.Fatal("rules or a relay out of nowhere")
	}
	deps.access = access.New(deps.db, nil)
	if d := fileDownloadDeps(deps); d.Exportable == nil {
		t.Fatal("the folder rules are not asked")
	}
}
