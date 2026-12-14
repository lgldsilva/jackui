package local

import (
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/lgldsilva/jackui/internal/access"
	"github.com/lgldsilva/jackui/internal/localcache"
)

func TestActiveCacheRejectsReplacedAndMissingSource(t *testing.T) {
	b, dir := cacheBrowser(t)
	file := filepath.Join(dir, "film.mp4")
	stamp := time.Unix(1234, 0)
	write := func(data string) {
		t.Helper()
		if err := os.WriteFile(file, []byte(data), 0600); err != nil {
			t.Fatal(err)
		}
		if err := os.Chtimes(file, stamp, stamp); err != nil {
			t.Fatal(err)
		}
	}
	write("old")
	cache, err := localcache.New(t.TempDir(), 1)
	if err != nil {
		t.Fatal(err)
	}
	defer cache.Close()
	s := access.New(nil, b)
	r := gin.New()
	r.Use(func(c *gin.Context) { setAuth(c, 1, false); c.Set("access.service", s) })
	r.POST("/cache", LocalCacheStart(b, cache))
	r.GET("/cache", LocalCacheStatus(b, cache))
	r.DELETE("/cache", LocalCacheDelete(b, cache))
	r.GET("/file", LocalFile(b, nil, cache))
	call := func(method, route string, want int) string {
		t.Helper()
		w := httptest.NewRecorder()
		r.ServeHTTP(w, httptest.NewRequest(method, route+"?mount=Test&path=film.mp4", nil))
		if w.Code != want {
			t.Fatalf("%s %s: got %d, want %d, %s", method, route, w.Code, want, w.Body)
		}
		return w.Body.String()
	}
	call("POST", "/cache", 202)
	deadline := time.Now().Add(3 * time.Second)
	for !strings.Contains(call("GET", "/cache", 200), `"ready"`) {
		if time.Now().After(deadline) {
			t.Fatal("cache not ready")
		}
		time.Sleep(time.Millisecond)
	}
	if err := os.Rename(file, file+".saved"); err != nil {
		t.Fatal(err)
	}
	write("new")
	if got := call("GET", "/file", 200); got != "new" {
		t.Errorf("reused data from replaced source: %s", got)
	}
	if got := call("GET", "/cache", 200); !strings.Contains(got, `"none"`) {
		t.Errorf("reused status from replaced source: %s", got)
	}
	if err := os.Remove(file); err != nil {
		t.Fatal(err)
	}
	call("GET", "/file", 404)
	call("GET", "/cache", 404)
	call("DELETE", "/cache", 404)
}

// An HLS session belongs to the file it was started from: a same-size,
// same-mtime replacement at the same path must not find it.
func TestHLSSessionKeyFollowsTheSourceFile(t *testing.T) {
	gin.SetMode(gin.TestMode)
	b, dir := cacheBrowser(t)
	file := filepath.Join(dir, "film.mkv")
	stamp := time.Unix(1234, 0)
	write := func(data string) os.FileInfo {
		t.Helper()
		if err := os.WriteFile(file, []byte(data), 0600); err != nil {
			t.Fatal(err)
		}
		if err := os.Chtimes(file, stamp, stamp); err != nil {
			t.Fatal(err)
		}
		st, err := os.Stat(file)
		if err != nil {
			t.Fatal(err)
		}
		return st
	}
	ctx := func(withService bool) *gin.Context {
		c, _ := gin.CreateTestContext(httptest.NewRecorder())
		c.Request = httptest.NewRequest("GET", "/", nil)
		setAuth(c, 1, false)
		if withService {
			c.Set("access.service", access.New(nil, b))
		}
		return c
	}
	old := write("old")
	if got := hlsMount(ctx(false), "Test", file, old); got != "Test" {
		t.Fatalf("key changed without the access service: %q", got)
	}
	first := hlsMount(ctx(true), "Test", file, old)
	if again := hlsMount(ctx(true), "Test", file, write("old")); again != first {
		t.Fatalf("same file, different key: %q != %q", again, first)
	}
	if err := os.Rename(file, file+".saved"); err != nil {
		t.Fatal(err)
	}
	if replaced := hlsMount(ctx(true), "Test", file, write("new")); replaced == first {
		t.Fatal("replaced source kept the session key")
	}

	// Segment requests re-derive the key from the file that is there now.
	mgr := hgBManager(t)
	r := gin.New()
	r.Use(func(c *gin.Context) { setAuth(c, 1, false); c.Set("access.service", access.New(nil, b)) })
	r.GET("/seg", LocalHLSSegment(b, mgr))
	if err := os.Remove(file); err != nil {
		t.Fatal(err)
	}
	w := hgBGET(t, r, "/seg?mount=Test&path=film.mkv&seg=seg_00000.ts")
	if w.Code != 404 || !strings.Contains(w.Body.String(), "not found") {
		t.Fatalf("missing source: %d %s", w.Code, w.Body)
	}
}

// The playlist and its segments build one key (audio and playback suffixes
// included); on a remote mount the inode is left out of it on purpose.
func TestHLSKeySuffixesAndRemoteSources(t *testing.T) {
	gin.SetMode(gin.TestMode)
	b, dir := cacheBrowser(t)
	file := filepath.Join(dir, "film.mkv")
	stamp := time.Unix(1234, 0)
	write := func(data string) os.FileInfo {
		t.Helper()
		if err := os.WriteFile(file, []byte(data), 0600); err != nil {
			t.Fatal(err)
		}
		if err := os.Chtimes(file, stamp, stamp); err != nil {
			t.Fatal(err)
		}
		st, err := os.Stat(file)
		if err != nil {
			t.Fatal(err)
		}
		return st
	}
	c, _ := gin.CreateTestContext(httptest.NewRecorder())
	c.Request = httptest.NewRequest("GET", "/?audio=2&playback=tab-1", nil)
	setAuth(c, 1, false)
	c.Set("access.service", access.New(nil, b))

	old := write("old")
	mount := hlsMount(c, "Test", file, old)
	key := localHLSKey(c, mount, "film.mkv", 2)
	if !strings.HasSuffix(key, "-a2-ptab-1") || key == localHLSKey(c, sessionMount(c, "Test"), "film.mkv", 2) {
		t.Fatalf("session key %q must carry both suffixes and the source", key)
	}

	prev := isRemoteFS
	isRemoteFS = func(string) bool { return true }
	t.Cleanup(func() { isRemoteFS = prev })
	remote := hlsMount(c, "Test", file, old)
	if err := os.Rename(file, file+".saved"); err != nil {
		t.Fatal(err)
	}
	if hlsMount(c, "Test", file, write("new")) != remote {
		t.Fatal("remote mount: a renumbered inode must not drop the session")
	}
	if hlsMount(c, "Test", file, write("longer")) == remote {
		t.Fatal("remote mount: a different size kept the session key")
	}
}

// Thumbnails and extracted subtitles are derived from a file like an HLS
// session is: with the service on they follow the exact file, so a
// replacement that keeps the size and the date never inherits them.
func TestDerivedCachesFollowTheSourceFile(t *testing.T) {
	gin.SetMode(gin.TestMode)
	b, dir := cacheBrowser(t)
	cache, err := localcache.New(t.TempDir(), 1)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(cache.Close)
	file := filepath.Join(dir, "film.mkv")
	stamp := time.Unix(1234, 0)
	write := func() os.FileInfo {
		t.Helper()
		if err := os.WriteFile(file, []byte("same size"), 0600); err != nil {
			t.Fatal(err)
		}
		if err := os.Chtimes(file, stamp, stamp); err != nil {
			t.Fatal(err)
		}
		st, err := os.Stat(file)
		if err != nil {
			t.Fatal(err)
		}
		return st
	}
	thumbs := t.TempDir()
	plain, _ := gin.CreateTestContext(httptest.NewRecorder())
	active, _ := gin.CreateTestContext(httptest.NewRecorder())
	active.Set("access.service", access.New(nil, b))

	names := func(c *gin.Context, st os.FileInfo) (thumb, vtt string) {
		return derivedPath(c, thumbCachePath(thumbs, file, 10, 320), file, nil),
			derivedPath(c, localSubVTTPath(cache, file, st, 3), file, st)
	}
	old := write()
	if thumb, vtt := names(plain, old); thumb != thumbCachePath(thumbs, file, 10, 320) || vtt != localSubVTTPath(cache, file, old, 3) {
		t.Fatal("without the service the keys must be the ones already on disk")
	}
	thumb, vtt := names(active, old)
	if again, againVTT := names(active, old); thumb != again || vtt != againVTT {
		t.Fatal("the same file must keep its keys")
	}
	if filepath.Dir(thumb) != thumbs || filepath.Ext(thumb) != ".jpg" || filepath.Ext(vtt) != ".vtt" {
		t.Fatalf("derived names left their cache: %s, %s", thumb, vtt)
	}
	if err := os.Rename(file, file+".saved"); err != nil {
		t.Fatal(err)
	}
	replaced := write() // another file: same path, size and date
	newThumb, newVTT := names(active, replaced)
	if newThumb == thumb {
		t.Error("the replacement inherited the old thumbnail")
	}
	if newVTT == vtt {
		t.Error("the replacement inherited the old subtitle")
	}
	if got := derivedPath(active, "", file, replaced); got != "" {
		t.Errorf("no cache, no name: got %q", got)
	}
}
