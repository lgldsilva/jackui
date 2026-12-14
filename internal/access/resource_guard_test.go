package access

import (
	"bytes"
	"fmt"
	"io/fs"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"syscall"
	"testing"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/lgldsilva/jackui/internal/auth"
)

// A real ServeContent transfer gets multiple writes. Revoke the share after
// the first byte range has passed and force the next time-based check.
type revokeWriter struct {
	*httptest.ResponseRecorder
	revoke func()
}

func (w *revokeWriter) Write(p []byte) (int, error) {
	n, err := w.ResponseRecorder.Write(p)
	if w.revoke != nil {
		w.revoke()
		w.revoke = nil
	}
	return n, err
}

func TestRevocationInsideSharedMediaResponse(t *testing.T) {
	f := newFolders(t)
	f.activate(t)
	base := f.createFilms()
	payload := bytes.Repeat([]byte("a"), 512*1024)
	if err := os.WriteFile(filepath.Join(f.mounts[1].Path, "ana/secret/Films/movie.mp4"), payload, 0600); err != nil {
		t.Fatal(err)
	}
	tm := auth.NewTokenManager(bytes.Repeat([]byte("k"), 32), time.Hour)
	token, _, err := tm.SignMedia(&auth.User{ID: f.guest, Username: "visita", Role: auth.RoleGuest})
	if err != nil {
		t.Fatal(err)
	}
	r := gin.New()
	var active *gin.Context
	r.Use(auth.Required(tm), f.svc.Enforce(), auth.GuestRestrict(), func(c *gin.Context) { active = c })
	g := r.Group("/api")
	f.svc.Register(g, g)
	w := &revokeWriter{httptest.NewRecorder(), func() {
		f.request(f.user, "DELETE", base, "", 204)
		active.Writer.(*playbackWriter).next = time.Time{}
	}}
	url := "/api" + base + "/media?path=movie.mp4&token=" + token
	r.ServeHTTP(w, httptest.NewRequest("GET", url, nil))
	if w.Code != 200 || w.Body.Len() == 0 || w.Body.Len() >= len(payload) {
		t.Fatalf("media got %d, sent %d", w.Code, w.Body.Len())
	}
	after := httptest.NewRecorder()
	r.ServeHTTP(after, httptest.NewRequest("GET", url, nil))
	if after.Code != 404 {
		t.Fatalf("request after revocation: %d", after.Code)
	}
}

func TestLocalRouteGuards(t *testing.T) {
	f := newFolders(t)
	f.activate(t)
	f.request(f.admin, "PUT", "/admin/permissions/resources", fmt.Sprintf(`{"userId":%d,"mount":"Common","version":0,"rules":[{"path":"Films","actions":["play","list","upload","delete"],"deny":true},{"path":"other","actions":["export"],"deny":true}]}`, f.user), 200)
	for _, file := range []string{"other", "unknown", "movie.mp4"} {
		if err := os.WriteFile(filepath.Join(f.mounts[0].Path, file), []byte("a"), 0600); err != nil {
			t.Fatal(err)
		}
	}
	tok := claims(f.user, auth.RoleUser, false)
	tok.Username = "ana"
	check := func(method, route, query string, want int) {
		t.Helper()
		r := gin.New()
		r.Use(func(c *gin.Context) { auth.SetClaims(c, tok) }, f.svc.Enforce())
		r.Handle(method, "/api/"+route, func(c *gin.Context) { c.Status(http.StatusNoContent) })
		w := httptest.NewRecorder()
		r.ServeHTTP(w, httptest.NewRequest(method, "/api/"+route+query, nil))
		if w.Code != want {
			t.Errorf("%s %s%s got %d want %d", method, route, query, w.Code, want)
		}
	}
	const hidden = "?mount=Common&path=Films/file.mp4"
	for _, route := range []string{"local/file", "local/list", "local/walk", "local/thumb", "local/audio/cover", "local/sidecar", "local/transcode", "local/hls/index.m3u8", "local/hls/seg", "preview/archive", "local/cache/status"} {
		check("GET", route, hidden, 403)
	}
	check("GET", "local/file", "?mount=Common&path=other", 204)
	check("GET", "local/file", "?mount=Common&path=other&download=1", 403)
	check("GET", "local/file", "?mount=Private&path=secret&user=bia", 403)
	check("GET", "local/file", "?mount=Private&path=secret/Films/movie.mp4", 204)
	check("GET", "local/file", "?mount=Common&path=unknown&download=1", 204)
	check("GET", "local/file", "?mount=Common&path=../file", 403)
	check("DELETE", "local/file", hidden, 403)
	check("POST", "local/clean-empty", "?mount=Common", 403)
	check("POST", "local/upload", hidden, 403)
	check("DELETE", "local/cache", hidden, 403)
	check("POST", "local/promote", "", 403)
	check("POST", "downloads/link", "", 403)
	check("POST", "publication/direct/batch", "", 403)
	check("GET", "stream/example/1", "", 204)
	check("GET", "search/stream", "", 204)
	tok = claims(f.guest, auth.RoleGuest, false)
	tok.Username = "visita"
	check("GET", "local/file", "?mount=Common&path=movie.mp4&download=1", 403)
}

func TestLocalPlaybackPinsOriginalFile(t *testing.T) {
	f := newFolders(t)
	f.activate(t)
	tok := claims(f.user, auth.RoleUser, false)
	tok.Username = "ana"
	file := filepath.Join(f.mounts[0].Path, "movie.mp4")
	if err := os.WriteFile(file, []byte("source"), 0600); err != nil {
		t.Fatal(err)
	}
	r := gin.New()
	r.Use(func(c *gin.Context) { auth.SetClaims(c, tok) }, f.svc.Enforce())
	r.GET("/api/local/file", func(c *gin.Context) {
		if _, err := c.Writer.WriteString("first"); err != nil {
			t.Fatal(err)
		}
		if err := os.Rename(file, file+".moved"); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(file, []byte("other"), 0600); err != nil {
			t.Fatal(err)
		}
		c.Writer.(*playbackWriter).next = time.Time{}
		if _, err := c.Writer.WriteString("more"); err == nil {
			t.Fatal("continued after source changed")
		}
	})
	w := httptest.NewRecorder()
	r.ServeHTTP(w, httptest.NewRequest("GET", "/api/local/file?mount=Common&path=movie.mp4", nil))
	if w.Body.String() != "first" {
		t.Fatalf("body %q", w.Body.String())
	}
}

func TestSameSourceDistrustsRemoteInodes(t *testing.T) {
	file := filepath.Join(t.TempDir(), "a.mp4")
	stamp := time.Unix(1234, 0)
	write := func(data string) os.FileInfo {
		t.Helper()
		if err := os.WriteFile(file, []byte(data), 0600); err != nil {
			t.Fatal(err)
		}
		if err := os.Chtimes(file, stamp, stamp); err != nil {
			t.Fatal(err)
		}
		info, err := os.Stat(file)
		if err != nil {
			t.Fatal(err)
		}
		return info
	}
	first := write("old")
	if err := os.Rename(file, file+".saved"); err != nil {
		t.Fatal(err)
	}
	replaced := write("new")
	s := &Service{}
	if s.sameSource(file, first, replaced) {
		t.Fatal("local disk: a replaced file passed as the original")
	}
	s.RemoteFS = func(string) bool { return true }
	if !s.sameSource(file, first, replaced) {
		t.Fatal("remote mount: an unchanged size and mtime must be enough")
	}
	if s.sameSource(file, first, write("longer")) {
		t.Fatal("remote mount: a different size passed as the original")
	}
}

// A mount that stops answering is not a revocation: a stream already being
// served survives a bounded run of unreadable rechecks and is cut when the run
// goes on. A request that starts while the mount is unreadable gets nothing.
func TestLocalPlaybackToleratesAnUnreadableMount(t *testing.T) {
	f := newFolders(t)
	f.activate(t)
	tok := claims(f.user, auth.RoleUser, false)
	tok.Username = "ana"
	file := filepath.Join(f.mounts[0].Path, "movie.mp4")
	if err := os.WriteFile(file, []byte("source"), 0600); err != nil {
		t.Fatal(err)
	}
	original, down := lstat, false
	lstat = func(p string) (os.FileInfo, error) {
		if down {
			return nil, &fs.PathError{Op: "lstat", Path: p, Err: syscall.EIO}
		}
		return original(p)
	}
	t.Cleanup(func() { lstat = original })

	served := 0
	r := gin.New()
	r.Use(func(c *gin.Context) { auth.SetClaims(c, tok) }, f.svc.Enforce())
	r.GET("/api/local/file", func(c *gin.Context) {
		served++
		recheck := func() error {
			c.Writer.(*playbackWriter).next = time.Time{}
			_, err := c.Writer.WriteString("x")
			return err
		}
		down = true
		for i := 1; i <= statGrace; i++ {
			if err := recheck(); err != nil {
				t.Fatalf("cut on unreadable recheck %d of %d", i, statGrace)
			}
		}
		down = false
		if err := recheck(); err != nil {
			t.Fatal("cut after the mount came back")
		}
		down = true
		for i := 1; i <= statGrace; i++ {
			if err := recheck(); err != nil {
				t.Fatalf("the run of misses did not start over (recheck %d)", i)
			}
		}
		if err := recheck(); err == nil {
			t.Fatal("still streaming while the mount stayed unreadable")
		}
	})
	get := func() int {
		w := httptest.NewRecorder()
		r.ServeHTTP(w, httptest.NewRequest("GET", "/api/local/file?mount=Common&path=movie.mp4", nil))
		return w.Code
	}
	if get(); served != 1 {
		t.Fatalf("handler ran %d times, want 1", served)
	}
	// down is still true: nothing was seen yet, so there is nothing to forgive.
	if code := get(); code != http.StatusForbidden || served != 1 {
		t.Fatalf("started a stream from an unreadable mount: status %d, served %d", code, served)
	}
}

// Missing is not unreadable: a source that is gone cuts the stream at once.
func TestLocalPlaybackCutsWhenSourceIsRemoved(t *testing.T) {
	f := newFolders(t)
	f.activate(t)
	tok := claims(f.user, auth.RoleUser, false)
	tok.Username = "ana"
	file := filepath.Join(f.mounts[0].Path, "movie.mp4")
	if err := os.WriteFile(file, []byte("source"), 0600); err != nil {
		t.Fatal(err)
	}
	r := gin.New()
	r.Use(func(c *gin.Context) { auth.SetClaims(c, tok) }, f.svc.Enforce())
	r.GET("/api/local/file", func(c *gin.Context) {
		if err := os.Remove(file); err != nil {
			t.Fatal(err)
		}
		c.Writer.(*playbackWriter).next = time.Time{}
		if _, err := c.Writer.WriteString("more"); err == nil {
			t.Fatal("continued after the source was removed")
		}
	})
	r.ServeHTTP(httptest.NewRecorder(), httptest.NewRequest("GET", "/api/local/file?mount=Common&path=movie.mp4", nil))
}

// A service without a file browser has no local file to pin: refused, never a crash.
func TestLocalPlaybackWithoutBrowserIsRefused(t *testing.T) {
	f := newFixture(t)
	f.activate(t)
	f.svc.Browser = nil
	tok := claims(f.user, auth.RoleUser, false)
	r := gin.New()
	r.Use(func(c *gin.Context) { auth.SetClaims(c, tok) }, f.svc.Enforce())
	r.GET("/api/local/file", func(c *gin.Context) { t.Error("served without a browser") })
	w := httptest.NewRecorder()
	r.ServeHTTP(w, httptest.NewRequest("GET", "/api/local/file?mount=Common&path=movie.mp4", nil))
	if w.Code != http.StatusForbidden {
		t.Fatalf("status %d, want 403", w.Code)
	}
}
