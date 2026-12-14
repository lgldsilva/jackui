package access

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/gin-gonic/gin"
	"github.com/lgldsilva/jackui/internal/auth"
	"github.com/lgldsilva/jackui/internal/config"
	"github.com/lgldsilva/jackui/internal/local"
)

type folderFixture struct {
	fixture
	t      *testing.T
	mounts []config.ExternalMount
}

func newFolders(t *testing.T) folderFixture {
	root := t.TempDir()
	mounts := []config.ExternalMount{{Name: "Common", Path: t.TempDir()}, {Name: "Private", Path: root, UserSubpath: true}}
	f := newFixture(t)
	f.svc.Browser = local.NewBrowser(mounts)
	dir := filepath.Join(root, "ana", "secret", "Films")
	if err := os.MkdirAll(dir, 0700); err != nil {
		t.Fatal(err)
	}
	for _, p := range []string{"movie.mp4", ".hidden.mp4", "private.txt", "../adjacent.mp4"} {
		if err := os.WriteFile(filepath.Join(dir, p), []byte("movie-data"), 0600); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.Symlink("..", filepath.Join(dir, "alias")); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink("../adjacent.mp4", filepath.Join(dir, "link.mp4")); err != nil {
		t.Fatal(err)
	}
	return folderFixture{f, t, mounts}
}

func (f folderFixture) request(uid int, method, url, body string, want int) string {
	f.t.Helper()
	gin.SetMode(gin.TestMode)
	r := gin.New()
	r.Use(func(c *gin.Context) { auth.SetClaims(c, claims(uid, auth.RoleUser, false)) }, f.svc.Enforce())
	g := r.Group("/api")
	f.svc.Register(g, g)
	req := httptest.NewRequest(method, "/api"+url, strings.NewReader(body))
	if strings.Contains(url, "/media?") {
		req.Header.Set("Range", "bytes=1-3")
	}
	w := httptest.NewRecorder()
	r.ServeHTTP(w, req)
	if w.Code != want {
		f.t.Fatalf("%s %s got %d want %d, %s", method, url, w.Code, want, w.Body)
	}
	return w.Body.String()
}

const createFilms = `{"mount":"Private","path":"secret/Films","username":"visita","actions":["list","play"]}`

func (f folderFixture) createFilms() string {
	raw := f.request(f.user, "POST", "/shares", createFilms, 200)
	var result shareView
	if err := json.Unmarshal([]byte(raw), &result); err != nil || result.ID <= 0 || result.Incoming {
		f.t.Fatalf("bad create %s", raw)
	}
	return fmt.Sprintf("/shares/%d", result.ID)
}

func TestShareSubtreeAndRevocation(t *testing.T) {
	f := newFolders(t)
	f.request(f.user, "POST", "/shares", createFilms, 403)
	f.activate(t)
	f.request(f.guest, "POST", "/shares", createFilms, 403)
	for _, pair := range [][2]string{{"Private", "Common"}, {"visita", "ana"}, {"Films", "Films/alias"}, {"Films", "../ana"}, {"play", "edit"}} {
		f.request(f.user, "POST", "/shares", strings.Replace(createFilms, pair[0], pair[1], 1), 400)
	}
	base := f.createFilms()
	f.request(f.user, "POST", "/shares", createFilms, 409)
	if ok, err := f.svc.AllowedTree(t.Context(), f.user, f.user, "Private", "secret", "move", true); err != nil || ok {
		t.Fatal(ok, err)
	}
	if shares := f.request(f.guest, "GET", "/shares", "", 200); strings.Contains(shares, "secret") || !strings.Contains(shares, `"incoming":true`) {
		t.Fatal(shares)
	}
	if shares := f.request(f.admin, "GET", "/shares", "", 200); shares != "[]" {
		t.Fatal(shares)
	}
	if entries := f.request(f.guest, "GET", base+"/files", "", 200); entries != `[{"name":"movie.mp4","path":"movie.mp4","isDir":false,"isPlayable":true}]` {
		t.Fatal(entries)
	}
	media := base + "/media?path=movie.mp4"
	if data := f.request(f.guest, "GET", media, "", 206); data != "ovi" {
		t.Fatal(data)
	}
	for _, id := range []int{f.user2, f.admin, f.user} {
		f.request(id, "GET", media, "", 404)
	}
	f.request(f.guest, "GET", base+"/files?path=alias", "", 404)
	f.request(f.guest, "GET", base+"/media?path=link.mp4", "", 404)
	for _, p := range []string{"../adjacent.mp4", "%2fmovie.mp4", ".hidden.mp4", "private.txt"} {
		f.request(f.guest, "GET", base+"/media?path="+p, "", 400)
	}
	f.request(f.admin, "DELETE", base, "", 404)
	f.request(f.user, "DELETE", base, "", http.StatusNoContent)
	f.request(f.guest, "GET", media, "", 404)
	var n int
	if err := f.svc.DB.QueryRowContext(t.Context(), `SELECT count(*) FROM access_audit WHERE operation LIKE 'shares.%' AND ref ~ '^[0-9]+$'`).Scan(&n); err != nil || n != 2 {
		t.Fatal(n, err)
	}
}

func TestShareRechecksAudienceRootAndAccounts(t *testing.T) {
	f := newFolders(t)
	f.activate(t)
	base := f.createFilms()
	media := base + "/media?path=movie.mp4"
	m := f.mounts[1]
	m.AllowedUsers = []string{"ana"}
	f.svc.Browser.SetMounts([]config.ExternalMount{m})
	f.request(f.guest, "GET", media, "", 404)
	if got := f.request(f.guest, "GET", "/shares", "", 200); got != "[]" {
		t.Fatal(got)
	}
	m = f.mounts[1]
	m.Path = t.TempDir()
	if err := os.MkdirAll(filepath.Join(m.Path, "ana/secret/Films"), 0700); err != nil {
		t.Fatal(err)
	}
	f.svc.Browser.SetMounts([]config.ExternalMount{m})
	f.request(f.guest, "GET", base+"/files", "", 404)
	f.svc.Browser.SetMounts(f.mounts)
	ctx := context.Background()
	if _, err := f.svc.SetOverrides(ctx, f.admin, f.user, map[string]bool{Play: false}, 0); err != nil {
		t.Fatal(err)
	}
	f.request(f.guest, "GET", media, "", 404)
	if got := f.request(f.user, "GET", "/shares", "", 200); got == "[]" {
		t.Fatal("owner must be able to revoke")
	}
	if _, err := f.svc.SetOverrides(ctx, f.admin, f.user, map[string]bool{}, 1); err != nil {
		t.Fatal(err)
	}
	f.request(f.guest, "GET", media, "", 206)
	for _, status := range []auth.Status{auth.StatusDisabled, auth.StatusActive} {
		if err := f.store.SetStatus(ctx, f.user, status); err != nil {
			t.Fatal(err)
		}
		f.request(f.guest, "GET", media, "", 404)
	}
}

// A share names a folder inside the personal root, never the root itself.
func TestShareRefusesThePersonalRoot(t *testing.T) {
	f := newFolders(t)
	f.activate(t)
	for _, path := range []string{`""`, `"."`, `"/"`} {
		f.request(f.user, "POST", "/shares", `{"mount":"Private","path":`+path+`,"username":"visita","actions":["list","play"]}`, 400)
	}
	if raw := f.request(f.user, "GET", "/shares", "", 200); strings.Contains(raw, `"visita"`) {
		t.Fatalf("the personal root was shared: %s", raw)
	}
	// The table refuses the empty path too, whoever writes the row.
	insert := func(path string) error {
		_, err := f.svc.DB.ExecContext(t.Context(), `INSERT INTO shares(owner_id,user_id,mount,mount_key,path,actions)
			VALUES($1,$2,'Private',repeat('a',64),$3,ARRAY['list'])`, f.user, f.guest, path)
		return err
	}
	if err := insert("Films"); err != nil {
		t.Fatalf("a named folder: %v", err)
	}
	if err := insert(""); err == nil {
		t.Fatal("the shares table accepted the personal root")
	}
}

// Sharing a folder gives somebody else access; it takes none from the owner.
// Only moving files stays closed, since it can change what the share shows.
func TestSharingAFolderDoesNotLimitItsOwner(t *testing.T) {
	f := newFolders(t)
	f.activate(t)
	if err := os.MkdirAll(filepath.Join(f.mounts[1].Path, "ana", "Films"), 0o700); err != nil {
		t.Fatal(err)
	}
	owner := claims(f.user, auth.RoleUser, false)
	owner.Username = "ana"
	ownerRoutes := map[string]string{
		"/api/downloads/dest/browse": "GET", "/api/downloads/dedup-check": "POST", "/api/downloads/link": "POST",
		"/api/publication/direct": "POST", "/api/publication/direct/batch": "POST",
	}
	moving := map[string]string{"/api/downloads/:id/promote": "POST", "/api/downloads/promote": "POST"}
	check := func(routes map[string]string, want int) {
		t.Helper()
		for route, method := range routes {
			if got := f.call(t, owner, method, route); got != want {
				t.Errorf("%s %s = %d, want %d", method, route, got, want)
			}
		}
	}
	check(ownerRoutes, http.StatusNoContent)
	check(moving, http.StatusNoContent)
	f.request(f.user, "POST", "/shares", `{"mount":"Private","path":"Films","username":"visita","actions":["list","play"]}`, 200)
	check(ownerRoutes, http.StatusNoContent)
	check(moving, http.StatusForbidden)
}
