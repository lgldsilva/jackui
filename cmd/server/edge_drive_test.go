package main

import (
	"archive/zip"
	"context"
	"encoding/base64"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/lgldsilva/jackui/internal/access"
	"github.com/lgldsilva/jackui/internal/auth"
	"github.com/lgldsilva/jackui/internal/config"
	"github.com/lgldsilva/jackui/internal/dbtest"
	"github.com/lgldsilva/jackui/internal/edgelibrary"
	"github.com/lgldsilva/jackui/internal/local"
	"github.com/lgldsilva/jackui/internal/mountcheck"
	"github.com/lgldsilva/jackui/internal/streamer"
	"github.com/lgldsilva/jackui/internal/subtitles"
)

var primaryKey = strings.Repeat("ab", 32)

// edgeDriveFixture is an edge with one library ("Drive") the primary published
// for ana (1) and the admin (2), not for bia (3).
type edgeDriveFixture struct {
	t       *testing.T
	router  *gin.Engine
	deps    *appDeps
	node    *edgelibrary.Node
	store   *edgelibrary.Store
	lib     edgelibrary.Library
	root    string
	primary *httptest.Server
	relayed []string
	mounted error
}

var edgeUsers = map[string]*auth.User{
	"ana":   {ID: 1, Username: "ana", Role: auth.RoleUser},
	"admin": {ID: 2, Username: "admin", Role: auth.RoleAdmin},
	"bia":   {ID: 3, Username: "bia", Role: auth.RoleUser},
	"guest": {ID: 4, Username: "guest", Role: auth.RoleGuest},
}

func newEdgeDrive(t *testing.T) *edgeDriveFixture {
	t.Helper()
	gin.SetMode(gin.TestMode)
	f := &edgeDriveFixture{t: t, root: t.TempDir()}
	f.primary = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		f.relayed = append(f.relayed, r.Method+" "+r.URL.RequestURI())
		_, _ = w.Write([]byte("from-primary"))
	}))
	t.Cleanup(f.primary.Close)
	f.writeFiles()

	db := dbtest.NewIsolatedDB(t)
	dbtest.SeedUsers(t, db, 1, 2, 3, 4)
	mounts := []config.ExternalMount{{Name: "Drive", Path: f.root, PlaybackLibraryID: "lib",
		PlaybackPoints: []config.PlaybackPoint{{Path: f.root, Source: "remote:"}}}}
	deps := routerDeps(t, config.NodeConfig{Role: config.NodeRoleEdge, PrimaryURL: f.primary.URL, EdgeLocalPlayback: true})
	deps.db = db
	deps.localBrowser = local.NewBrowser(mounts)
	deps.tokenMgr = auth.NewTokenManager([]byte("test-secret-key-32-bytes-long!!"), time.Minute)
	favs, err := streamer.NewFavorites(db)
	if err != nil {
		t.Fatal(err)
	}
	deps.streamSrv.SetFavorites(favs)
	links, err := subtitles.NewLinksStore(db)
	if err != nil {
		t.Fatal(err)
	}
	deps.subtitleLinks = links
	deps.subtitlesAuto = subtitles.NewAutoFetcher(nil, links, nil, func() (string, bool) { return "", false })
	deps.access = access.New(db, deps.localBrowser)
	if f.store, err = edgelibrary.NewStore(db); err != nil {
		t.Fatal(err)
	}
	f.lib = edgelibrary.Library{Name: "Drive", LibraryID: "lib", Path: f.root, AllowedUsers: []string{"ana", "admin", "guest"}, MountKey: primaryKey}
	f.node = edgelibrary.NewNode(edgelibrary.NodeConfig{Published: f.store, Mounts: mounts, Browser: deps.localBrowser,
		Verify: func(mountcheck.Expectation) (mountcheck.Mount, error) { return mountcheck.Mount{ID: 1}, f.mounted }})
	deps.useEdgeNode(f.node)
	f.deps = deps
	f.publish()
	f.router = setupRouter(deps)
	return f
}

func (f *edgeDriveFixture) writeFiles() {
	f.t.Helper()
	for name, body := range map[string]string{"open/movie.mp4": "drive-bytes", "secret/movie.mp4": "secret-bytes", "open/movie.srt": "1\n00:00:01,000 --> 00:00:02,000\nhi\n"} {
		p := filepath.Join(f.root, name)
		if err := os.MkdirAll(filepath.Dir(p), 0o700); err != nil {
			f.t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(body), 0o600); err != nil {
			f.t.Fatal(err)
		}
	}
	outside := filepath.Join(f.t.TempDir(), "outside.mp4")
	if err := os.WriteFile(outside, []byte("outside-bytes"), 0o600); err != nil {
		f.t.Fatal(err)
	}
	if err := os.Symlink(outside, filepath.Join(f.root, "open", "link.mp4")); err != nil {
		f.t.Fatal(err)
	}
	for _, dir := range []string{"open", "secret"} {
		z, err := os.Create(filepath.Join(f.root, dir, "book.zip"))
		if err != nil {
			f.t.Fatal(err)
		}
		zw := zip.NewWriter(z)
		if _, err = zw.Create("page1.jpg"); err != nil {
			f.t.Fatal(err)
		}
		if err = errors.Join(zw.Close(), z.Close()); err != nil {
			f.t.Fatal(err)
		}
	}
}

func (f *edgeDriveFixture) publish() {
	f.t.Helper()
	if err := errors.Join(f.store.Replace(f.t.Context(), []edgelibrary.Library{f.lib}), f.node.Refresh(f.t.Context())); err != nil {
		f.t.Fatal(err)
	}
}

func (f *edgeDriveFixture) exec(query string, args ...any) {
	f.t.Helper()
	if _, err := f.deps.db.ExecContext(f.t.Context(), query, args...); err != nil {
		f.t.Fatalf("%s: %v", query, err)
	}
}

// do sends a request as user and tells whether the primary answered it.
func (f *edgeDriveFixture) do(user, method, path, body string) (w *httptest.ResponseRecorder, relayed bool) {
	f.t.Helper()
	token, _, err := f.deps.tokenMgr.SignAccess(edgeUsers[user])
	if err != nil {
		f.t.Fatal(err)
	}
	req := httptest.NewRequest(method, "/api"+path, strings.NewReader(body))
	req.Header.Set("Authorization", "Bearer "+token)
	req.Header.Set("Content-Type", "application/json")
	before := len(f.relayed)
	w = httptest.NewRecorder()
	f.router.ServeHTTP(w, req)
	return w, len(f.relayed) > before
}

func (f *edgeDriveFixture) expect(user, method, path string, code int, relayed bool) string {
	f.t.Helper()
	w, r := f.do(user, method, path, "")
	if w.Code != code || r != relayed {
		f.t.Errorf("%s %s %s = %d (relayed %v), want %d (relayed %v): %.200s", user, method, path, w.Code, r, code, relayed, w.Body)
	}
	return w.Body.String()
}

func TestEdgeServesItsOwnDrive(t *testing.T) {
	f := newEdgeDrive(t)
	if got := f.expect("ana", "GET", "/local/file?mount=Drive&path=open/movie.mp4", 200, false); got != "drive-bytes" {
		t.Errorf("file = %q", got)
	}
	f.expect("ana", "HEAD", "/local/file?mount=Drive&path=open/movie.mp4", 404, false) // as on the primary
	if got := f.expect("ana", "GET", "/local/list?mount=Drive&path=open", 200, false); !strings.Contains(got, "movie.mp4") {
		t.Errorf("list = %s", got)
	}
	f.expect("ana", "GET", "/local/walk?mount=Drive&path=open", 200, false)
	f.expect("ana", "GET", "/local/sidecars?mount=Drive&path=open/movie.mp4", 200, false)
	if got := f.expect("ana", "GET", "/preview/archive?mount=Drive&path=open/book.zip", 200, false); !strings.Contains(got, "page1.jpg") {
		t.Errorf("archive = %s", got)
	}
	// The primary keeps every write, the shared state and the other mounts.
	for _, r := range [][2]string{
		{"DELETE", "/local/file?mount=Drive&path=open/movie.mp4"}, {"POST", "/local/upload?mount=Drive&path=open"},
		{"POST", "/local/move"}, {"POST", "/local/promote"}, {"GET", "/local/hidden?mount=Drive"},
		{"GET", "/local/duplicates?mount=Drive"}, {"GET", "/local/cache/status?mount=Drive&path=open/movie.mp4"},
		{"GET", "/local/file?mount=Disk&path=a.mp4"}, {"GET", "/local/hls/seg?mount=Disk&path=a&seg=seg_00000.ts"},
		{"GET", "/preview/archive?mount=Disk&path=a.zip"}, {"GET", "/local/route-of-a-newer-primary?mount=Drive"},
		{"PATCH", "/local/file?mount=Drive&path=open/movie.mp4"}, {"GET", "/local/subtitles/auto?mount=Disk&path=a.mkv"}, {"GET", "/local/mounts"},
	} {
		f.expect("ana", r[0], r[1], 200, true)
	}
	if _, err := os.Stat(filepath.Join(f.root, "open", "movie.mp4")); err != nil {
		t.Fatalf("a mutation touched the edge's mount: %v", err)
	}
}

func TestEdgeDriveAudienceAndCurtain(t *testing.T) {
	f := newEdgeDrive(t)
	const movie = "/local/file?mount=Drive&path=open/movie.mp4"
	for _, path := range []string{movie, "/local/list?mount=Drive", "/preview/archive?mount=Drive&path=open/book.zip",
		"/local/hls/index.m3u8?mount=Drive&path=open/movie.mp4"} {
		if w, relayed := f.do("bia", "GET", path, ""); w.Code < 400 || relayed {
			t.Errorf("bia, outside the audience, got %d (relayed %v) for %s", w.Code, relayed, path)
		}
	}
	for _, path := range []string{"../../etc/passwd", "open/link.mp4"} {
		if w, relayed := f.do("ana", "GET", "/local/file?mount=Drive&path="+path, ""); w.Code < 400 || relayed {
			t.Errorf("escape %s got %d (relayed %v)", path, w.Code, relayed)
		}
	}
	hash := "local-" + base64.RawURLEncoding.EncodeToString([]byte(`{"mount":"Drive","path":"secret/movie.mp4"}`))
	secret := []string{"/local/list?mount=Drive&path=secret", "/local/file?mount=Drive&path=secret/movie.mp4",
		"/preview/archive?mount=Drive&path=secret/book.zip", "/local/subtitles/auto/" + hash + "/0"}
	for _, path := range secret { // they exist: only the curtain can turn them into a 404
		f.expect("ana", "GET", path, 200, false)
	}
	f.exec(`INSERT INTO hidden_local_paths (user_id, mount, path) VALUES (1, 'Drive', 'secret')`)
	for _, path := range secret {
		f.expect("ana", "GET", path, 404, false)
	}
	// Withdrawing ana on the primary reaches this node with the next refresh.
	f.expect("ana", "GET", movie, 200, false)
	f.lib.AllowedUsers = []string{"admin"}
	f.publish()
	if w, relayed := f.do("ana", "GET", movie, ""); w.Code < 400 || relayed {
		t.Errorf("after the withdrawal: %d (relayed %v)", w.Code, relayed)
	}
	f.expect("admin", "GET", movie, 200, false)
}

// Folder rules are saved on the primary under its own key. The edge's
// filesystem has another fingerprint and must still honor them.
func TestEdgeDriveAppliesThePrimaryFolderRules(t *testing.T) {
	f := newEdgeDrive(t)
	f.exec(`UPDATE access_policy SET active = true, version = version + 1`)
	f.exec(`INSERT INTO resource_permissions (user_id, mount, mount_key, path, actions, deny) VALUES
		(1, 'Drive', '` + primaryKey + `', '', '{play,list}', true), (1, 'Drive', '` + primaryKey + `', 'open', '{play,list}', false),
		(3, 'Drive', '` + primaryKey + `', 'open', '{play}', true)`)
	f.deps.access.Invalidate()
	f.expect("ana", "GET", "/local/file?mount=Drive&path=open/movie.mp4", 200, false)
	for _, path := range []string{"/local/file?mount=Drive&path=secret/movie.mp4", "/preview/archive?mount=Drive&path=secret/book.zip"} {
		f.expect("ana", "GET", path, 403, false)
	}
	// The session opens although the mount's root is denied to ana.
	f.expect("ana", "POST", "/local/playback?sourceMount=Drive&action=start&playback=p1-0123456789abcdef0123456789abcdef", 200, false)
}

func TestEdgeDrivePlaybackAndBatchFollowTheMount(t *testing.T) {
	f := newEdgeDrive(t)
	const session = "&action=start&playback=p1-0123456789abcdef0123456789abcdef"
	f.expect("ana", "POST", "/local/playback?sourceMount=Drive"+session, 200, false)
	f.expect("ana", "POST", "/local/playback?sourceMount=Disk"+session, 200, true)
	f.expect("ana", "POST", "/local/playback?x=1"+session, 200, true)
	for mount, relayed := range map[string]bool{"Drive": false, "Disk": true} {
		w, r := f.do("ana", "POST", "/local/play/batch", `{"mount":"`+mount+`","paths":["open/movie.mp4"]}`)
		if w.Code != 200 || r != relayed {
			t.Errorf("batch on %s = %d (relayed %v): %s", mount, w.Code, r, w.Body)
		}
	}
	if _, relayed := f.do("ana", "POST", "/local/play/batch", `not json`); !relayed {
		t.Error("a body without a mount belongs to the primary")
	}
	f.mounted = mountcheck.ErrNotMounted
	f.expect("ana", "POST", "/local/playback?sourceMount=Drive"+session, 200, false) // the media request reports it
}

func TestEdgeDriveUnavailableIsNeverRelayed(t *testing.T) {
	f := newEdgeDrive(t)
	paths := []string{"/local/file?mount=Drive&path=open/movie.mp4", "/local/list?mount=Drive",
		"/local/hls/seg?mount=Drive&path=open/movie.mp4&seg=seg_00000.ts", "/preview/archive?mount=Drive&path=open/book.zip"}
	f.mounted = mountcheck.ErrNotReadOnly
	for _, path := range paths {
		if got := f.expect("ana", "GET", path, 503, false); !strings.Contains(got, errEdgeUnavailable) {
			t.Errorf("%s: %s", path, got)
		}
	}
	f.mounted = nil
	f.lib.Name = "Renamed on the primary"
	f.publish()
	for _, path := range paths {
		f.expect("ana", "GET", path, 503, false)
	}
}

func TestEdgeDriveWithoutThePrimary(t *testing.T) {
	f := newEdgeDrive(t)
	f.primary.Close()
	if got := f.expect("ana", "GET", "/local/mounts", 200, false); !strings.Contains(got, `"Drive"`) {
		t.Errorf("mounts = %s", got)
	}
	if got := f.expect("bia", "GET", "/local/mounts", 200, false); strings.Contains(got, "Drive") {
		t.Errorf("bia sees %s", got)
	}
	f.expect("ana", "GET", "/local/file?mount=Drive&path=open/movie.mp4", 200, false)
	f.expect("ana", "GET", "/local/file?mount=Disk&path=a.mp4", http.StatusBadGateway, false)
	f.expect("admin", "GET", "/mounts", http.StatusBadGateway, false)
}

// A primary that lost power answers nothing on connections that look alive.
func TestEdgeMountListDoesNotWaitForASilentPrimary(t *testing.T) {
	f := newEdgeDrive(t)
	release := make(chan struct{})
	f.primary.Config.Handler = http.HandlerFunc(func(http.ResponseWriter, *http.Request) { <-release })
	defer close(release)
	f.deps.edgeDrive.mountsWait = 100 * time.Millisecond
	if got := f.expect("ana", "GET", "/local/mounts", 200, false); !strings.Contains(got, `"Drive"`) {
		t.Errorf("mounts = %s", got)
	}
}

// Two mounts share a name by mistake: the primary enforces the restricted one,
// so the open twin's audience must never reach an edge.
func TestPublisherIgnoresAnOpenTwin(t *testing.T) {
	db, root := dbtest.NewIsolatedDB(t), t.TempDir()
	mounts := []config.ExternalMount{{Name: "Drive", Path: root, AllowedUsers: []string{"admin"}}, {Name: "drive ", Path: root, PlaybackLibraryID: "x"},
		{Name: "Drive", Path: root, PlaybackLibraryID: "lib"}, {Name: "Other", Path: root, PlaybackLibraryID: "lib"}}
	deps := &appDeps{cfg: &config.Config{External: config.ExternalConfig{Mounts: mounts}}, db: db, localBrowser: local.NewBrowser(mounts)}
	initEdgeLibraries(deps)
	defer deps.cleanup[0]()
	if err := deps.edgePublisher.Publish(t.Context()); err != nil {
		t.Fatal(err)
	}
	libs, err := deps.edgePublisher.Store.List(t.Context())
	if err != nil || len(libs) != 1 || libs[0].Name != "Other" {
		t.Fatalf("published %+v (%v), want only Other", libs, err)
	}
}

func TestInitEdgeLibraries(t *testing.T) {
	db := dbtest.NewIsolatedDB(t)
	root := t.TempDir()
	mounts := []config.ExternalMount{{Name: "Drive", Path: root, PlaybackLibraryID: "lib", PlaybackPoints: []config.PlaybackPoint{{Path: root, Source: "r:"}}}}
	start := func(node config.NodeConfig) *appDeps {
		deps := &appDeps{cfg: &config.Config{Node: node, External: config.ExternalConfig{Mounts: mounts}}, db: db, localBrowser: local.NewBrowser(mounts)}
		deps.access = access.New(db, deps.localBrowser)
		initEdgeLibraries(deps)
		t.Cleanup(func() {
			for _, stop := range deps.cleanup {
				stop()
			}
		})
		return deps
	}
	initEdgeLibraries(&appDeps{cfg: &config.Config{}}) // no database: nothing to do
	if d := start(config.NodeConfig{Role: config.NodeRoleEdge}); d.edgeDrive != nil || d.edgePublisher != nil {
		t.Fatal("the flag is off: the edge must keep relaying everything")
	}
	primary := start(config.NodeConfig{})
	key, err := access.MountFingerprint(primary.localBrowser, "Drive")
	if err != nil {
		t.Fatal(err)
	}
	edge := start(config.NodeConfig{Role: config.NodeRoleEdge, EdgeLocalPlayback: true})
	ctx, cancel := context.WithTimeout(t.Context(), 20*time.Second)
	defer cancel()
	for {
		if got, ok := edge.access.MountKey("Drive"); ok {
			if got != key {
				t.Fatalf("key = %q, want the primary's %q", got, key)
			}
			break
		}
		select {
		case <-ctx.Done():
			t.Fatal("the edge never received the published library")
		case <-time.After(50 * time.Millisecond):
		}
	}
	keyOf := mountKeyOf(primary)
	if _, err := keyOf("Nope"); err == nil {
		t.Error("an unknown mount has no key")
	}
	primary.localBrowser.SetMounts([]config.ExternalMount{{Name: "Gone", Path: filepath.Join(root, strconv.Itoa(1))}})
	if _, err := keyOf("Gone"); !errors.Is(err, access.ErrUnavailable) {
		t.Errorf("a missing mount: %v", err)
	}
}
