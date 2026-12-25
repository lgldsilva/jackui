package local

import (
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/gin-gonic/gin"

	"github.com/lgldsilva/jackui/internal/access"
	"github.com/lgldsilva/jackui/internal/auth"
	"github.com/lgldsilva/jackui/internal/config"
	"github.com/lgldsilva/jackui/internal/handlers/httpshared"
	lb "github.com/lgldsilva/jackui/internal/local"
	"github.com/lgldsilva/jackui/internal/privateroots"
	"github.com/lgldsilva/jackui/internal/streamer"
)

const (
	privateMount = "Google Drive privado"
	parentMount  = "Google Drive"
)

// privateFixture is a node with a private Drive folder and every wrong way to
// mount it: from above, from below, on the same path without the split.
type privateFixture struct {
	t    *testing.T
	base string
	b    *lb.Browser
	r    *gin.Engine
	as   *auth.Claims
}

func newPrivateFixture(t *testing.T, policy bool) *privateFixture {
	t.Helper()
	gin.SetMode(gin.TestMode)
	f := &privateFixture{t: t, base: t.TempDir()}
	for _, file := range []string{
		"privado/Rafaella/only-rafaella.txt", "privado/Rafaella/Pack/deep-rafaella.mp3", "privado/ana/only-ana.txt",
		"privado/removed/only-removed.txt", "privado/loose.txt", "films/common.txt", "privado2/sibling.txt",
	} {
		p := filepath.Join(f.base, file)
		if err := os.MkdirAll(filepath.Dir(p), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte("content of "+filepath.Base(file)), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	root := filepath.Join(f.base, "privado")
	if err := os.Symlink(root, filepath.Join(f.base, "link")); err != nil {
		t.Fatal(err)
	}
	f.b = lb.NewBrowser([]config.ExternalMount{
		{Name: privateMount, Path: root, UserSubpath: true, AllowedUsers: []string{"Rafaella", "ana", "novato", "boss", "A/B", ".", ".."}},
		{Name: parentMount, Path: f.base},
		{Name: "Above", Path: filepath.Dir(f.base)},
		{Name: "Flat", Path: root},
		{Name: "Below", Path: filepath.Join(root, "Rafaella")},
		{Name: "Link", Path: filepath.Join(f.base, "link")},
		{Name: "Split parent", Path: f.base, UserSubpath: true},
	})
	privateroots.Default.Replace([]string{root})
	t.Cleanup(func() { privateroots.Default.Replace(nil) })

	db := seededPool(t)
	for id, name := range map[int]string{1: "Rafaella", 2: "ana", 3: "boss", 4: "novato", 5: "A/B", 6: ".", 7: ".."} {
		role := "user"
		if name == "boss" {
			role = "admin"
		}
		if _, err := db.Exec(`UPDATE users SET username=$2, role=$3, status='active' WHERE id=$1`, id, name, role); err != nil {
			t.Fatal(err)
		}
	}
	if policy {
		if _, err := db.Exec(`INSERT INTO access_policy(id, active) VALUES (1, true) ON CONFLICT (id) DO UPDATE SET active=true`); err != nil {
			t.Fatal(err)
		}
	}
	s := streamer.NewForTesting()
	f.r = gin.New()
	f.r.Use(func(c *gin.Context) { c.Set("auth.claims", f.as) }, access.New(db, f.b).Enforce())
	g := f.r.Group("/api/local", LocalHiddenGate(s))
	g.GET("/list", LocalList(f.b, s))
	g.GET("/walk", LocalWalk(f.b, s))
	g.GET("/file", LocalFile(f.b, nil, nil))
	g.GET("/play", LocalPlay(f.b, nil, nil))
	g.GET("/probe", LocalProbe(f.b))
	g.GET("/sidecars", LocalSidecars(f.b))
	g.GET("/thumb", LocalThumb(f.b))
	g.GET("/transcode", LocalTranscode(f.b))
	g.GET("/duplicates", LocalDuplicates(f.b, s))
	g.DELETE("/file", LocalDelete(f.b, nil, s))
	g.POST("/clean-empty", LocalCleanEmptyDirs(f.b))
	g.POST("/play/batch", LocalPlayBatch(f.b, s))
	g.POST("/rename", LocalRename(f.b, nil, s))
	g.POST("/move", LocalMoveEntry(f.b, nil, s, nil))
	return f
}

func (f *privateFixture) signIn(id int, name string) {
	f.as = &auth.Claims{UserID: id, Username: name, Role: auth.RoleUser}
	if name == "boss" {
		f.as.Role = auth.RoleAdmin
	}
}

func (f *privateFixture) ask(method, route string, q map[string]string) *httptest.ResponseRecorder {
	f.t.Helper()
	v := url.Values{}
	for k, x := range q {
		v.Set(k, x)
	}
	w := httptest.NewRecorder()
	f.r.ServeHTTP(w, httptest.NewRequest(method, "/api/local/"+route+"?"+v.Encode(), nil))
	return w
}

func bothPolicies(t *testing.T, run func(*testing.T, *privateFixture)) {
	for name, policy := range map[string]bool{"policy off": false, "policy on": true} {
		t.Run(name, func(t *testing.T) { run(t, newPrivateFixture(t, policy)) })
	}
}

func TestPrivateDriveShowsEachUserTheirOwn(t *testing.T) {
	bothPolicies(t, func(t *testing.T, f *privateFixture) {
		for id, name := range map[int]string{1: "Rafaella", 2: "ana"} {
			f.signIn(id, name)
			own := "only-" + strings.ToLower(name) + ".txt"
			w := f.ask("GET", "list", map[string]string{"mount": privateMount})
			if w.Code != 200 || !strings.Contains(w.Body.String(), own) || strings.Count(w.Body.String(), `"name":"only-`) != 1 {
				t.Errorf("%s lists %d %s", name, w.Code, w.Body)
			}
			if w = f.ask("GET", "file", map[string]string{"mount": privateMount, "path": own}); w.Code != 200 || w.Body.String() != "content of "+own {
				t.Errorf("%s opens %d %s", name, w.Code, w.Body)
			}
		}
		// The mount is read-only and nobody creates the folder: no file yet is
		// an empty list, not an error.
		f.signIn(4, "novato")
		if err := os.Chmod(filepath.Join(f.base, "privado"), 0o500); err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = os.Chmod(filepath.Join(f.base, "privado"), 0o700) }) // #nosec G302 -- test dir
		if w := f.ask("GET", "list", map[string]string{"mount": privateMount}); w.Code != 200 || w.Body.String() != "[]" {
			t.Errorf("a user without files: %d %s", w.Code, w.Body)
		}
	})
}

var privateReads = []string{"list", "walk", "file", "play", "probe", "sidecars", "thumb", "transcode", "duplicates"}

// No way in, by any route, mount, path, target or odd username.
func TestPrivateDriveHidesOthers(t *testing.T) {
	type try struct{ mount, path, user string }
	tries := []try{
		{privateMount, "only-rafaella.txt", "Rafaella"},
		{privateMount, "", "Rafaella"},
		{privateMount, ".", "Rafaella"},
		{privateMount, ".", ""},
		{privateMount, "Rafaella/only-rafaella.txt", ""},
		{privateMount, "../Rafaella/only-rafaella.txt", ""},
		{privateMount, "../Rafaella", ""},
		{privateMount, "..", ""},
		{privateMount, "", "."},
		{privateMount, "Rafaella", ".."},
		{"Split parent", "Rafaella/only-rafaella.txt", "privado"},
		{"Split parent", "../privado/Rafaella", ""},
	}
	for _, m := range []string{parentMount, "Flat", "Below", "Link"} {
		for _, p := range []string{"", ".", "privado", "privado/Rafaella", "privado/Rafaella/only-rafaella.txt", "Rafaella", "Rafaella/only-rafaella.txt", "only-rafaella.txt", "link/Rafaella", "link/Rafaella/only-rafaella.txt", "Pack"} {
			tries = append(tries, try{m, p, ""}, try{m, p, "Rafaella"})
		}
	}
	bothPolicies(t, func(t *testing.T, f *privateFixture) {
		for id, name := range map[int]string{2: "ana", 4: "novato", 5: "A/B", 6: ".", 7: "..", 8: "", 3: "boss"} {
			f.signIn(id, name)
			for _, x := range tries {
				if name == "boss" && x.mount == privateMount {
					continue // an administrator may: TestPrivateDriveOpensToAdmins
				}
				for _, route := range privateReads {
					w := f.ask("GET", route, map[string]string{"mount": x.mount, "path": x.path, "user": x.user})
					body := w.Body.String()
					for _, leak := range []string{"content of only-r", "deep-rafaella", "only-removed", "loose.txt", `"name":"Rafaella"`, `"name":"privado"`} {
						if strings.Contains(body, leak) {
							t.Errorf("%q GET %s %+v leaks %q: %d %s", name, route, x, leak, w.Code, body)
						}
					}
					if route == "file" && w.Code == 200 && x.path != "" {
						t.Errorf("%q opened %+v", name, x)
					}
				}
			}
		}
		f.signIn(2, "ana")
		w := postJSON(t, f.r, "/api/local/play/batch?user=Rafaella", gin.H{"mount": privateMount, "paths": []string{"Pack/deep-rafaella.mp3"}})
		if strings.Contains(w.Body.String(), `"url"`) {
			t.Errorf("batch: %d %s", w.Code, w.Body)
		}
	})
}

// A mount above keeps serving everything that is not private.
func TestParentMountKeepsItsOwnFiles(t *testing.T) {
	bothPolicies(t, func(t *testing.T, f *privateFixture) {
		f.signIn(2, "ana")
		w := f.ask("GET", "walk", map[string]string{"mount": "Above", "path": filepath.Base(f.base)})
		if w.Code != 200 || strings.Contains(w.Body.String(), "ana.txt") || !strings.Contains(w.Body.String(), "sibling.txt") {
			t.Errorf("walk: %d %s", w.Code, w.Body)
		}
		w = f.ask("GET", "list", map[string]string{"mount": parentMount})
		if !strings.Contains(w.Body.String(), `"films"`) || !strings.Contains(w.Body.String(), `"privado2"`) {
			t.Errorf("list: %d %s", w.Code, w.Body)
		}
		if w = f.ask("GET", "file", map[string]string{"mount": parentMount, "path": "films/common.txt"}); w.Code != 200 {
			t.Errorf("a common file: %d", w.Code)
		}
	})
}

func TestPrivateDriveOpensToAdmins(t *testing.T) {
	bothPolicies(t, func(t *testing.T, f *privateFixture) {
		f.signIn(3, "boss")
		if w := f.ask("GET", "list", map[string]string{"mount": privateMount}); w.Code != 200 || w.Body.String() != "[]" {
			t.Errorf("an administrator starts in their own folder: %d %s", w.Code, w.Body)
		}
		// "removed" has no account and is in no audience: its files stay reachable.
		for _, who := range []string{"Rafaella", "ana", "removed"} {
			file := "only-" + strings.ToLower(who) + ".txt"
			w := f.ask("GET", "list", map[string]string{"mount": privateMount, "user": who})
			if w.Code != 200 || !strings.Contains(w.Body.String(), `"path":"`+file+`"`) {
				t.Errorf("folder of %s: %d %s", who, w.Code, w.Body)
			}
			if w = f.ask("GET", "file", map[string]string{"mount": privateMount, "user": who, "path": file}); w.Code != 200 || w.Body.String() != "content of "+file {
				t.Errorf("file of %s: %d %s", who, w.Code, w.Body)
			}
		}
		if w := f.ask("GET", "walk", map[string]string{"mount": privateMount, "user": "Rafaella", "path": "Pack"}); w.Code != 200 || !strings.Contains(w.Body.String(), "deep-rafaella.mp3") {
			t.Errorf("walk: %d %s", w.Code, w.Body)
		}
		if w := f.ask("GET", "play", map[string]string{"mount": privateMount, "user": "Rafaella", "path": "Pack/deep-rafaella.mp3"}); w.Code != 200 {
			t.Errorf("play: %d %s", w.Code, w.Body)
		}
		for _, who := range []string{".", "..", "ana/..", "Rafaella/Pack"} {
			if w := f.ask("GET", "list", map[string]string{"mount": privateMount, "user": who}); w.Code == 200 {
				t.Errorf("target %q: %s", who, w.Body)
			}
		}
	})
}

// With the policy on, an administrator reads private folders and nothing else
// of another account.
func TestAdminViewIsReadOnlyAndPrivateOnly(t *testing.T) {
	f := newPrivateFixture(t, true)
	f.signIn(3, "boss")
	for _, x := range []struct{ method, route, mount string }{
		{"GET", "list", "Split parent"}, {"GET", "file", parentMount}, {"GET", "duplicates", privateMount},
		{"DELETE", "file", privateMount}, {"POST", "clean-empty", privateMount}, {"POST", "play/batch", privateMount}, {"GET", "list", ""},
	} {
		if w := f.ask(x.method, x.route, map[string]string{"mount": x.mount, "user": "ana", "path": "only-ana.txt"}); w.Code != http.StatusForbidden {
			t.Errorf("%s %s on %q: %d, want 403", x.method, x.route, x.mount, w.Code)
		}
	}
	if _, err := os.Stat(filepath.Join(f.base, "privado/ana/only-ana.txt")); err != nil {
		t.Error(err)
	}
}

// Nobody takes everybody's files away by acting on a folder above them.
func TestFoldersHoldingPrivateFilesStayPut(t *testing.T) {
	bothPolicies(t, func(t *testing.T, f *privateFixture) {
		outer := lb.NewBrowser([]config.ExternalMount{{Name: "Outer", Path: filepath.Dir(f.base)}, {Name: "Else", Path: t.TempDir()}})
		dir := filepath.Base(f.base)
		r := gin.New()
		r.Use(func(c *gin.Context) { setAuth(c, 3, true) })
		r.DELETE("/file", LocalDelete(outer, nil, nil))
		r.POST("/rename", LocalRename(outer, nil, nil))
		r.POST("/move", LocalMoveEntry(outer, nil, nil, nil))
		r.POST("/clean", LocalCleanEmptyDirs(f.b))
		for _, w := range []*httptest.ResponseRecorder{
			serveDelete(r, "/file?mount=Outer&path="+dir),
			postJSON(t, r, "/rename", gin.H{"mount": "Outer", "path": dir, "newName": "x"}),
			postJSON(t, r, "/move", gin.H{"srcMount": "Outer", "srcPath": dir, "dstMount": "Else", "dstPath": ""}),
		} {
			if w.Code < 400 || !strings.Contains(w.Body.String(), errHoldsPrivate.Error()) {
				t.Errorf("answer: %d %s", w.Code, w.Body)
			}
		}
		empty := filepath.Join(f.base, "privado/ana/empty")
		if err := os.Mkdir(empty, 0o700); err != nil {
			t.Fatal(err)
		}
		if w := hgBPost(r, "/clean?mount="+url.QueryEscape(parentMount)); w.Code != 200 {
			t.Errorf("clean: %d %s", w.Code, w.Body)
		}
		if _, err := os.Stat(empty); err != nil {
			t.Errorf("cleaning the parent reached a private folder: %v", err)
		}
	})
}

func serveDelete(r *gin.Engine, target string) *httptest.ResponseRecorder {
	w := httptest.NewRecorder()
	r.ServeHTTP(w, httptest.NewRequest(http.MethodDelete, target, nil))
	return w
}

func hgBPost(r *gin.Engine, target string) *httptest.ResponseRecorder {
	w := httptest.NewRecorder()
	r.ServeHTTP(w, httptest.NewRequest(http.MethodPost, target, nil))
	return w
}

func TestPromotionHintsLeavePrivateFoldersOut(t *testing.T) {
	f := newPrivateFixture(t, false)
	if got := localContextFor(f.base, "m", "x").DestFolders; !slices.Contains(got, "films") || slices.Contains(got, "privado") {
		t.Errorf("folders = %v", got)
	}
}

func TestLocalPromoteNeverWritesIntoPrivateFolders(t *testing.T) {
	f := newPrivateFixture(t, false)
	r := gin.New()
	r.Use(func(c *gin.Context) { setAuth(c, 3, true) })
	r.POST("/promote", LocalPromote(LocalPromoteDeps{Browser: f.b, SharedDir: f.base}))
	for _, sub := range []string{"privado", "privado/ana", "link/ana", "privado/new"} {
		w := postJSON(t, r, "/promote", gin.H{"mount": parentMount, "path": "films/common.txt", "targetSubdir": sub})
		if w.Code != http.StatusBadRequest || !strings.Contains(w.Body.String(), httpshared.ErrPrivateFolder.Error()) {
			t.Errorf("%s: %d %s", sub, w.Code, w.Body)
		}
	}
	// An edited destination goes through its own path.
	w := postJSON(t, r, "/promote", gin.H{"mount": parentMount, "path": "films/common.txt", "overrides": gin.H{"films/common.txt": "privado/ana/common.txt"}})
	if w.Code == 200 {
		t.Errorf("override: %d %s", w.Code, w.Body)
	}
	if _, err := os.Stat(filepath.Join(f.base, "films/common.txt")); err != nil {
		t.Errorf("the file left its place: %v", err)
	}
}

// An administrator looking at two users never gets one's HLS session for the
// other: same mount, same path, another folder.
func TestSessionKeyFollowsTheViewedFolder(t *testing.T) {
	f := newPrivateFixture(t, true)
	svc := access.New(nil, f.b)
	keys := map[string]string{}
	for _, viewed := range []string{"", "Rafaella", "ana"} {
		c, _ := newTestCtx()
		c.Set("auth.claims", &auth.Claims{UserID: 3, Username: "boss", Role: auth.RoleAdmin})
		c.Set("access.service", svc)
		c.Set("access.viewed", viewed)
		key := sessionMount(c, privateMount)
		if other, dup := keys[key]; dup || key == "unavailable" {
			t.Errorf("%q and %q share the key %s", viewed, other, key)
		}
		keys[key] = viewed
	}
}

func TestLinksBetweenPrivateFoldersLeadNowhere(t *testing.T) {
	bothPolicies(t, func(t *testing.T, f *privateFixture) {
		if err := os.Symlink("../Rafaella", filepath.Join(f.base, "privado/ana/l")); err != nil {
			t.Fatal(err)
		}
		f.signIn(2, "ana")
		for route, path := range map[string]string{"file": "l/only-rafaella.txt", "list": "l"} {
			if w := f.ask("GET", route, map[string]string{"mount": privateMount, "path": path}); strings.Contains(w.Body.String(), "only-rafaella.txt\"") || (route == "file" && w.Code == 200) {
				t.Errorf("%s: %d %s", route, w.Code, w.Body)
			}
		}
	})
}
