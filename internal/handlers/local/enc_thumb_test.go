package local

import (
	"bytes"
	"image"
	"image/color"
	"image/png"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/gin-gonic/gin"
)

func withThumbCache(t *testing.T) string {
	t.Helper()
	orig := localThumbCacheDir
	dir := filepath.Join(t.TempDir(), "thumbs")
	localThumbCacheDir = dir
	t.Cleanup(func() { localThumbCacheDir = orig })
	return dir
}

func pngBytes(t *testing.T) []byte {
	t.Helper()
	img := image.NewRGBA(image.Rect(0, 0, 8, 8))
	for x := 0; x < 8; x++ {
		img.Set(x, x, color.RGBA{R: 200, A: 255})
	}
	var buf bytes.Buffer
	if err := png.Encode(&buf, img); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

func thumbGET(t *testing.T, b http.Handler, url string) *httptest.ResponseRecorder {
	t.Helper()
	w := httptest.NewRecorder()
	b.ServeHTTP(w, httptest.NewRequest("GET", url, nil))
	return w
}

func TestLocalThumbEncryptedGuards(t *testing.T) {
	cache := withThumbCache(t)
	b, _, root := newEncMount(t, map[string][]byte{"p.png": pngBytes(t), "h.heic": []byte("heic")})
	r := gin.New()
	r.GET("/thumb", LocalThumb(b))

	// HEIC needs a real path for heif-convert: unavailable, never a ciphertext path.
	if w := thumbGET(t, r, "/thumb?mount=Media&path=h.heic"); w.Code != http.StatusNoContent {
		t.Fatalf("heic status = %d, want 204", w.Code)
	}
	if w := thumbGET(t, r, "/thumb?mount=Media&path=gone.png"); w.Code != http.StatusNotFound {
		t.Fatalf("missing status = %d, want 404", w.Code)
	}
	if w := thumbGET(t, r, "/thumb?mount=Media&path=notes.txt"); w.Code != http.StatusNoContent {
		t.Fatalf("unsupported status = %d, want 204", w.Code)
	}
	b.SetCrypto(nil)
	if w := thumbGET(t, r, "/thumb?mount=Media&path=p.png"); w.Code != http.StatusNotFound {
		t.Fatalf("no key store status = %d, want 404", w.Code)
	}
	assertNoDiskWrites(t, root)
	if ents, _ := os.ReadDir(cache); len(ents) != 0 {
		t.Fatalf("a refused thumbnail left cache files: %v", ents)
	}
}

func TestLocalThumbEncryptedImageIsCachedByIdentity(t *testing.T) {
	if !hasBinary("ffmpeg") {
		t.Skip("ffmpeg not installed")
	}
	cache := withThumbCache(t)
	b, fsys, root := newEncMount(t, map[string][]byte{"p.png": pngBytes(t)})
	r := gin.New()
	r.GET("/thumb", LocalThumb(b))

	w := thumbGET(t, r, "/thumb?mount=Media&path=p.png&w=160")
	if w.Code != http.StatusOK || w.Header().Get("Content-Type") != "image/jpeg" {
		t.Fatalf("status = %d ct=%q body=%q", w.Code, w.Header().Get("Content-Type"), w.Body.String())
	}
	if !bytes.HasPrefix(w.Body.Bytes(), []byte{0xff, 0xd8}) {
		t.Fatal("body is not a JPEG")
	}
	ents, err := os.ReadDir(cache)
	if err != nil || len(ents) != 1 {
		t.Fatalf("cache = %v, %v", ents, err)
	}
	if strings.Contains(ents[0].Name(), "p.png") || !strings.HasSuffix(ents[0].Name(), ".jpg") {
		t.Fatalf("cache name leaks the plaintext name: %s", ents[0].Name())
	}
	assertNoDiskWrites(t, root)

	// Second request: served from the cache, the decrypted loopback is not hit
	// (only the single validation open happens).
	before := fsys.openCount()
	w2 := thumbGET(t, r, "/thumb?mount=Media&path=p.png&w=160")
	if w2.Code != http.StatusOK || !bytes.Equal(w2.Body.Bytes(), w.Body.Bytes()) {
		t.Fatalf("cached status = %d", w2.Code)
	}
	if got := fsys.openCount() - before; got != 1 {
		t.Fatalf("cached request opened the view %d times, want 1", got)
	}

	// A different plaintext size is a different version: a new cache entry.
	fsys.mu.Lock()
	fsys.files["p.png"] = append(pngBytes(t), 0)
	fsys.mu.Unlock()
	if w3 := thumbGET(t, r, "/thumb?mount=Media&path=p.png&w=160"); w3.Code != http.StatusOK {
		t.Fatalf("changed status = %d", w3.Code)
	}
	if ents, _ := os.ReadDir(cache); len(ents) != 2 {
		t.Fatalf("changed file reused the stale cache entry: %v", ents)
	}
}

func TestLocalThumbEncryptedVideoFrame(t *testing.T) {
	video := mpeg4Video(t)
	withThumbCache(t)
	b, _, root := newEncMount(t, map[string][]byte{"v.mp4": video})
	r := gin.New()
	r.GET("/thumb", LocalThumb(b))
	w := thumbGET(t, r, "/thumb?mount=Media&path=v.mp4&at=0")
	if w.Code != http.StatusOK || !bytes.HasPrefix(w.Body.Bytes(), []byte{0xff, 0xd8}) {
		t.Fatalf("status = %d len=%d", w.Code, w.Body.Len())
	}
	assertNoDiskWrites(t, root)
}

func TestLocalThumbEncryptedUndecodableLeavesNegativeMarker(t *testing.T) {
	if !hasBinary("ffmpeg") {
		t.Skip("ffmpeg not installed")
	}
	cache := withThumbCache(t)
	b, _, _ := newEncMount(t, map[string][]byte{"bad.png": []byte("definitely not a png")})
	r := gin.New()
	r.GET("/thumb", LocalThumb(b))
	if w := thumbGET(t, r, "/thumb?mount=Media&path=bad.png"); w.Code != http.StatusNoContent {
		t.Fatalf("status = %d, want 204", w.Code)
	}
	ents, _ := os.ReadDir(cache)
	if len(ents) != 1 || !strings.HasSuffix(ents[0].Name(), ".empty") {
		t.Fatalf("negative marker missing: %v", ents)
	}
	// The marker short-circuits the next request.
	if w := thumbGET(t, r, "/thumb?mount=Media&path=bad.png"); w.Code != http.StatusNoContent {
		t.Fatalf("second status = %d", w.Code)
	}
}

func TestEncryptedThumbSourceLoopbackLifecycle(t *testing.T) {
	b, _, _ := newEncMount(t, map[string][]byte{"p.png": pngBytes(t)})
	c, _ := newTestCtx()
	src, ok := encryptedThumbSource(b, c, "Media", "p.png", thumbKindImage)
	if !ok {
		t.Fatal("source refused")
	}
	if !strings.HasPrefix(src.capture, "http://127.0.0.1:") || src.version != int64(len(pngBytes(t))) {
		t.Fatalf("source = %+v", src)
	}
	if strings.Contains(src.key, "/tmp") || !strings.Contains(src.key, "Media") {
		t.Fatalf("cache identity must be logical, got %q", src.key)
	}
	resp, err := http.Get(src.capture)
	if err != nil || resp.StatusCode != http.StatusOK {
		t.Fatalf("loopback with token: %v %v", resp, err)
	}
	_ = resp.Body.Close()
	// Without the per-source token the loopback is not a way to read the file.
	noTok := src.capture[:strings.Index(src.capture, "?")]
	resp, err = http.Get(noTok)
	if err != nil || resp.StatusCode != http.StatusNotFound {
		t.Fatalf("loopback without token: %v %v", resp, err)
	}
	_ = resp.Body.Close()
	src.release()
	if resp, err := http.Get(src.capture); err == nil {
		_ = resp.Body.Close()
		t.Fatal("loopback still serving after release")
	}
}
