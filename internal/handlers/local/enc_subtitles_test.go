package local

import (
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/gin-gonic/gin"

	"github.com/lgldsilva/jackui/internal/auth"
	"github.com/lgldsilva/jackui/internal/config"
	lb "github.com/lgldsilva/jackui/internal/local"
	"github.com/lgldsilva/jackui/internal/localcache"
)

func subExtractEncRouter(t *testing.T, b *lb.Browser, cache *localcache.Cache) *gin.Engine {
	t.Helper()
	r := gin.New()
	r.Use(withClaims(&auth.Claims{UserID: 1, Username: "alice", Role: auth.RoleUser}))
	r.GET("/sub", LocalSubtitleExtract(b, cache))
	return r
}

// failingFFmpeg replaces ffmpeg on PATH with a script that always fails.
func failingFFmpeg(t *testing.T) {
	t.Helper()
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "ffmpeg"), []byte("#!/bin/sh\necho boom >&2\nexit 1\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", dir+string(os.PathListSeparator)+os.Getenv("PATH"))
}

func TestLocalSubtitleExtractEncryptedValidation(t *testing.T) {
	b, _, _ := newEncMount(t, map[string][]byte{"m.mkv": []byte("x")})
	r := subExtractEncRouter(t, b, nil)
	for url, want := range map[string]int{
		"/sub?mount=Media&track=1":                 http.StatusBadRequest,
		"/sub?mount=Media&path=m.mkv":              http.StatusBadRequest,
		"/sub?mount=Media&path=m.mkv&track=abc":    http.StatusBadRequest,
		"/sub?mount=Media&path=gone.mkv&track=1":   http.StatusNotFound,
		"/sub?mount=Media&path=..%2Fx.mkv&track=1": http.StatusNotFound,
	} {
		if w := hgBGET(t, r, url); w.Code != want {
			t.Errorf("%s: status = %d, want %d (%s)", url, w.Code, want, w.Body.String())
		}
	}
	// A mount restricted to someone else stays forbidden, encrypted or not.
	root := t.TempDir()
	locked := lb.NewBrowser([]config.ExternalMount{{Name: "Media", Path: root, Encrypt: true, AllowedUsers: []string{"bob"}}})
	locked.SetCrypto(newEncFS(root, map[string][]byte{"m.mkv": []byte("x")}))
	r = subExtractEncRouter(t, locked, nil)
	if w := hgBGET(t, r, "/sub?mount=Media&path=m.mkv&track=1"); w.Code != http.StatusForbidden {
		t.Fatalf("restricted mount status = %d, want 403", w.Code)
	}
	// No key store: the file is reported missing, never read as ciphertext.
	b.SetCrypto(nil)
	r = subExtractEncRouter(t, b, nil)
	if w := hgBGET(t, r, "/sub?mount=Media&path=m.mkv&track=1"); w.Code != http.StatusNotFound {
		t.Fatalf("no key store status = %d, want 404", w.Code)
	}
}

func TestLocalSubtitleExtractEncryptedCachesAndServes(t *testing.T) {
	stubFFmpeg(t)
	b, fsys, root := newEncMount(t, map[string][]byte{"m.mkv": []byte("container")})
	cache, err := localcache.New(t.TempDir(), 1)
	if err != nil {
		t.Fatal(err)
	}
	defer cache.Close()
	r := subExtractEncRouter(t, b, cache)

	w := hgBGET(t, r, "/sub?mount=Media&path=m.mkv&track=2")
	if w.Code != http.StatusOK || !strings.HasPrefix(w.Body.String(), "WEBVTT") {
		t.Fatalf("status = %d body = %q", w.Code, w.Body.String())
	}
	subs, _ := filepath.Glob(filepath.Join(cache.Root(), "subs", "*.vtt"))
	if len(subs) != 1 {
		t.Fatalf("cached VTT files = %v", subs)
	}
	// A different track is a different cache entry.
	if w := hgBGET(t, r, "/sub?mount=Media&path=m.mkv&track=3"); w.Code != http.StatusOK {
		t.Fatalf("track 3 status = %d", w.Code)
	}
	if subs, _ = filepath.Glob(filepath.Join(cache.Root(), "subs", "*.vtt")); len(subs) != 2 {
		t.Fatalf("tracks must not share a cache entry: %v", subs)
	}
	// The repeat is served from the cache: it must not need ffmpeg anymore.
	failingFFmpeg(t)
	before := fsys.openCount()
	w = hgBGET(t, r, "/sub?mount=Media&path=m.mkv&track=2")
	if w.Code != http.StatusOK || !strings.HasPrefix(w.Body.String(), "WEBVTT") {
		t.Fatalf("cached status = %d body = %q", w.Code, w.Body.String())
	}
	if got := fsys.openCount() - before; got != 1 {
		t.Fatalf("cache hit opened the decrypted view %d times, want only the existence check", got)
	}
	assertNoDiskWrites(t, root)
}

func TestLocalSubtitleExtractEncryptedFFmpegFailure(t *testing.T) {
	failingFFmpeg(t)
	b, _, root := newEncMount(t, map[string][]byte{"m.mkv": []byte("container")})
	cache, err := localcache.New(t.TempDir(), 1)
	if err != nil {
		t.Fatal(err)
	}
	defer cache.Close()
	r := subExtractEncRouter(t, b, cache)
	w := hgBGET(t, r, "/sub?mount=Media&path=m.mkv&track=1")
	if w.Code != http.StatusBadGateway {
		t.Fatalf("status = %d, want 502 (%s)", w.Code, w.Body.String())
	}
	if subs, _ := filepath.Glob(filepath.Join(cache.Root(), "subs", "*")); len(subs) != 0 {
		t.Fatalf("a failed extraction was cached: %v", subs)
	}
	assertNoDiskWrites(t, root)
}

// Real ffmpeg reads an embedded track through the decrypted loopback source.
func TestLocalSubtitleExtractEncryptedRealTrack(t *testing.T) {
	if !hasBinary("ffmpeg") {
		t.Skip("ffmpeg not installed")
	}
	dir := t.TempDir()
	srt := filepath.Join(dir, "s.srt")
	if err := os.WriteFile(srt, []byte("1\n00:00:00,000 --> 00:00:00,800\nhello encrypted\n\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	mkv := filepath.Join(dir, "m.mkv")
	out, err := exec.Command("ffmpeg", "-v", "error", "-f", "lavfi", "-i", "testsrc=d=1:s=64x64:r=5",
		"-i", srt, "-c:v", "mpeg4", "-c:s", "srt", "-y", mkv).CombinedOutput()
	if err != nil {
		t.Skipf("cannot build the fixture: %v %s", err, out)
	}
	data, err := os.ReadFile(mkv)
	if err != nil {
		t.Fatal(err)
	}
	b, _, _ := newEncMount(t, map[string][]byte{"m.mkv": data})
	r := subExtractEncRouter(t, b, nil)
	w := hgBGET(t, r, "/sub?mount=Media&path=m.mkv&track=1")
	if w.Code != http.StatusOK || !strings.Contains(w.Body.String(), "hello encrypted") {
		t.Fatalf("status = %d body = %q", w.Code, w.Body.String())
	}
}

// UserSubpath + encrypted: the key store sees the user's own namespace only; a
// non-admin ?user= override is ignored, an admin's is honoured.
func TestLocalSubtitleExtractEncryptedUserScope(t *testing.T) {
	stubFFmpeg(t)
	root := t.TempDir()
	b := lb.NewBrowser([]config.ExternalMount{{Name: "Media", Path: root, Encrypt: true, UserSubpath: true}})
	fsys := newEncFS(root, map[string][]byte{"alice/m.mkv": []byte("a"), "bob/only.mkv": []byte("b")})
	b.SetCrypto(fsys)

	r := gin.New()
	r.Use(withClaims(&auth.Claims{UserID: 1, Username: "alice", Role: auth.RoleUser}))
	r.GET("/sub", LocalSubtitleExtract(b, nil))
	if w := hgBGET(t, r, "/sub?mount=Media&path=m.mkv&track=1"); w.Code != http.StatusOK {
		t.Fatalf("own file status = %d", w.Code)
	}
	if w := hgBGET(t, r, "/sub?mount=Media&path=only.mkv&track=1&user=bob"); w.Code != http.StatusNotFound {
		t.Fatalf("non-admin ?user= crossed the boundary: %d", w.Code)
	}
	admin := gin.New()
	admin.Use(withClaims(&auth.Claims{UserID: 2, Username: "root", Role: auth.RoleAdmin}))
	admin.GET("/sub", LocalSubtitleExtract(b, nil))
	if w := hgBGET(t, admin, "/sub?mount=Media&path=only.mkv&track=1&user=bob"); w.Code != http.StatusOK {
		t.Fatalf("admin view-as status = %d (%s)", w.Code, w.Body.String())
	}
}
