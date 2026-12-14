package local

import (
	"github.com/lgldsilva/jackui/internal/config"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/gin-gonic/gin"
	"github.com/lgldsilva/jackui/internal/access"
	lb "github.com/lgldsilva/jackui/internal/local"
)

func localPolicyFixture(t *testing.T) (*gin.Engine, *access.Service, string) {
	t.Helper()
	b, root := hgBBrowser(t)
	db := seededPool(t, 1)
	s := access.New(db, b)
	r := gin.New()
	r.Use(func(c *gin.Context) {
		setAuth(c, 1, true)
		c.Set("access.service", s)
	})
	for _, dir := range []string{"movies", "movies/private", "dest"} {
		if err := os.Mkdir(filepath.Join(root, dir), 0700); err != nil {
			t.Fatal(err)
		}
	}
	for _, file := range []string{"movies/ok.mp3", "movies/private/hidden.mp3", "movies/restricted.mp3", "movies/ok.srt", "movies/private.srt"} {
		if err := os.WriteFile(filepath.Join(root, file), []byte("x"), 0600); err != nil {
			t.Fatal(err)
		}
	}
	return r, s, root
}

func denyPath(t *testing.T, s *access.Service, rel string, actions ...string) {
	t.Helper()
	_, err := s.DB.Exec(`INSERT INTO resource_permissions(user_id,mount,mount_key,path,actions,deny)
VALUES (1,'Test',repeat('0',64),$1,$2,true)`, rel, actions)
	if err != nil {
		t.Fatal(err)
	}
}

func TestLocalACLListWalkBatchAndSidecars(t *testing.T) {
	r, s, root := localPolicyFixture(t)
	b := s.Browser
	r.GET("/list", LocalList(b, nil))
	r.GET("/walk", LocalWalk(b, nil))
	r.GET("/sidecars", LocalSidecars(b))
	r.GET("/sidecar", LocalSidecarRead(b))
	r.POST("/batch", LocalPlayBatch(b, nil))
	r.GET("/mounts", LocalMounts(b))
	denyPath(t, s, "movies/private", "list")
	denyPath(t, s, "movies/private.srt", "play")
	denyPath(t, s, "movies/restricted.mp3", "play")
	if err := os.Symlink(filepath.Join(root, "movies/private/hidden.mp3"), filepath.Join(root, "movies/link.mp3")); err != nil {
		t.Fatal(err)
	}
	for _, url := range []string{"/list?mount=Test&path=movies", "/walk?mount=Test&path=movies"} {
		w := hgBGET(t, r, url)
		body := w.Body.String()
		if w.Code != 200 || strings.Contains(body, `"name":"private"`) || strings.Contains(body, "hidden.mp3") || strings.Contains(body, "link.mp3") || !strings.Contains(body, "ok.mp3") {
			t.Fatalf("%s: %d %s", url, w.Code, body)
		}
	}
	w := postJSON(t, r, "/batch", gin.H{"mount": "Test", "paths": []string{"movies/ok.mp3", "movies/restricted.mp3", "movies/link.mp3", "movies/private/hidden.mp3"}})
	if w.Code != 200 || strings.Count(w.Body.String(), `"url"`) != 1 || strings.Count(w.Body.String(), "not found") != 3 {
		t.Fatalf("batch: %d %s", w.Code, w.Body.String())
	}
	w = hgBGET(t, r, "/sidecars?mount=Test&path=movies/ok.mp3")
	if w.Code != 200 || strings.Contains(w.Body.String(), "private.srt") || !strings.Contains(w.Body.String(), "ok.srt") {
		t.Fatalf("sidecars: %d %s", w.Code, w.Body.String())
	}
	w = hgBGET(t, r, "/sidecar?mount=Test&path=movies/ok.mp3&name=private.srt")
	if w.Code != http.StatusForbidden {
		t.Fatalf("sidecar: %d %s", w.Code, w.Body.String())
	}
	w = hgBGET(t, r, "/mounts")
	if w.Code != 200 || strings.Contains(w.Body.String(), root) || !strings.Contains(w.Body.String(), "Test") {
		t.Fatalf("mounts: %d %s", w.Code, w.Body.String())
	}
}

func TestLocalACLMutationsBeforeSideEffects(t *testing.T) {
	r, s, root := localPolicyFixture(t)
	b := s.Browser
	r.POST("/move", LocalMoveEntry(b, nil, nil, nil))
	r.POST("/rename", LocalRename(b, nil, nil))
	r.POST("/mkdir", LocalMkdir(b, nil))
	r.POST("/text", LocalWriteText(b, nil))
	r.POST("/hidden", LocalSetHidden(b, nil))
	r.POST("/lock", LocalSetFolderLock(b, nil))
	r.POST("/dedup", LocalDuplicatesDelete(b, nil, nil))
	denyPath(t, s, "movies/private", "delete", "list")
	denyPath(t, s, "dest/ok.mp3", "move")
	denyPath(t, s, "movies/new", "create", "rename")
	denyPath(t, s, "movies/ok.mp3", "edit")
	denyPath(t, s, "movies/ok (1).mp3", "upload")
	denyPath(t, s, "movies/.keep", "edit")
	for _, tc := range []struct {
		route string
		body  gin.H
	}{
		{"/move", gin.H{"srcMount": "Test", "srcPath": "movies/ok.mp3", "dstMount": "Test", "dstPath": "dest"}},
		{"/rename", gin.H{"mount": "Test", "path": "movies/restricted.mp3", "newName": "new"}},
		{"/rename", gin.H{"mount": "Test", "path": "movies", "newName": "renamed"}},
		{"/mkdir", gin.H{"mount": "Test", "parentPath": "movies", "name": "new"}},
		{"/text", gin.H{"mount": "Test", "path": "movies/new", "content": "x"}},
		{"/text", gin.H{"mount": "Test", "path": "movies/ok.mp3", "content": "changed"}},
		{"/hidden", gin.H{"mount": "Test", "path": "movies/private", "hidden": true}},
		{"/lock", gin.H{"mount": "Test", "path": "movies", "locked": true}},
		{"/dedup", gin.H{"mount": "Test", "paths": []string{"movies/ok.mp3", "movies/private/hidden.mp3"}}},
	} {
		w := postJSON(t, r, tc.route, tc.body)
		if w.Code != 403 {
			t.Errorf("%s: %d %s", tc.route, w.Code, w.Body.String())
		}
	}
	c, w := newTestCtx()
	setAuth(c, 1, true)
	c.Set("access.service", s)
	c.Request = httptest.NewRequest("POST", "/upload?mount=Test&path=movies", nil)
	dir := filepath.Join(root, "movies")
	f, _, ok := createUploadFile(c, dir, filepath.Join(dir, "ok.mp3"), "ok.mp3")
	if ok || w.Code != http.StatusForbidden {
		if f != nil {
			_ = f.Close()
		}
		t.Fatalf("collision reached restricted destination, status=%d", w.Code)
	}
	data, err := os.ReadFile(filepath.Join(root, "movies/ok.mp3"))
	if err != nil || string(data) != "x" {
		t.Fatalf("unexpected mutation %s: %v", data, err)
	}
}

func TestLocalACLQueuedMoveAndCacheRevocation(t *testing.T) {
	_, s, root := localPolicyFixture(t)
	if _, err := s.DB.Exec(`UPDATE users SET role='admin', status='active', username='test' WHERE id=1`); err != nil {
		t.Fatal(err)
	}
	if _, err := s.DB.Exec("INSERT INTO access_policy(id, active, version) VALUES (1, true, 1) ON CONFLICT (id) DO UPDATE SET active=true"); err != nil {
		t.Fatal(err)
	}
	c, _ := newTestCtx()
	setAuth(c, 1, true)
	c.Set("access.service", s)
	a := callerAccess(c)
	req := moveEntryReq{SrcMount: "Test", SrcPath: "movies/ok.mp3", DstMount: "Test", DstPath: "dest"}
	src := filepath.Join(root, req.SrcPath)
	dst := filepath.Join(root, "dest/ok.mp3")
	st, err := os.Stat(src)
	if err != nil {
		t.Fatal(err)
	}
	if !a.recheckMove(req, src, dst, st) {
		t.Fatal("valid move rejected")
	}
	if _, err := s.DB.Exec("UPDATE access_policy SET active=false"); err != nil {
		t.Fatal(err)
	}
	if a.recheckMove(req, src, dst, st) {
		t.Fatal("move survived policy deactivation")
	}
	if _, err := s.DB.Exec("UPDATE access_policy SET active=true"); err != nil {
		t.Fatal(err)
	}
	denyPath(t, s, "dest/ok.mp3", "move")
	if a.recheckMove(req, src, dst, st) {
		t.Fatal("revoked move accepted")
	}
	denyPath(t, s, "movies/private", "play")
	out, ok := filterScopedReads(c, "Test", []lb.Entry{{Path: req.SrcPath}, {Path: "movies/private/hidden.mp3"}})
	if !ok || len(out) != 1 || out[0].Path != req.SrcPath {
		t.Fatalf("wrong cache selection: %+v", out)
	}
}

func TestLocalACLCacheIdentity(t *testing.T) {
	c, _ := newTestCtx()
	if sessionMount(c, "Test") != "Test" || cacheMount(c, "Test") != "Test" {
		t.Fatal("changed inactive key")
	}
	b := lb.NewBrowser([]config.ExternalMount{{Name: "Test", Path: t.TempDir(), UserSubpath: true}})
	setAuth(c, 1, false)
	c.Set("access.service", access.New(nil, b))
	c.Set("access.version", int64(1))
	key := sessionMount(c, "Test")
	cacheKey := cacheMount(c, "Test")
	c.Set("access.version", int64(2))
	if key != sessionMount(c, "Test") || cacheKey == cacheMount(c, "Test") {
		t.Fatal("wrong policy revision handling")
	}
	setAuth(c, 2, false)
	if key == sessionMount(c, "Test") {
		t.Fatal("recycled username reused a private session")
	}
	setAuth(c, 1, false)
	b.SetMounts([]config.ExternalMount{{Name: "Test", Path: t.TempDir(), UserSubpath: true}})
	if key == sessionMount(c, "Test") {
		t.Fatal("changed mount reused a private session")
	}
}
