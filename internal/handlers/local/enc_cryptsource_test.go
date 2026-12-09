package local

import (
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/gin-gonic/gin"

	"github.com/lgldsilva/jackui/internal/auth"
	"github.com/lgldsilva/jackui/internal/localstream"
)

func loopbackGET(t *testing.T, url string, hdr map[string]string) (*http.Response, string) {
	t.Helper()
	req, err := http.NewRequest(http.MethodGet, url, nil)
	if err != nil {
		t.Fatal(err)
	}
	for k, v := range hdr {
		req.Header.Set(k, v)
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatalf("GET %s: %v", url, err)
	}
	defer resp.Body.Close()
	body, _ := io.ReadAll(resp.Body)
	return resp, string(body)
}

func TestDecryptedSourceRequiresTokenAndHonoursRange(t *testing.T) {
	b, _, _ := newEncMount(t, map[string][]byte{"a.mkv": []byte("0123456789")})
	src, err := serveDecryptedMount(b, "Media", "a.mkv", "")
	if err != nil {
		t.Fatal(err)
	}
	defer src.Close()
	if !strings.HasPrefix(src.URL(), "http://127.0.0.1:") {
		t.Fatalf("source not loopback-bound: %s", src.URL())
	}
	// No token / wrong token: indistinguishable 404, no data.
	base := src.URL()[:strings.Index(src.URL(), "?")]
	for _, u := range []string{base, base + "?t=", base + "?t=wrong"} {
		if resp, body := loopbackGET(t, u, nil); resp.StatusCode != http.StatusNotFound || strings.Contains(body, "0123") {
			t.Fatalf("%s -> %d %q", u, resp.StatusCode, body)
		}
	}
	resp, body := loopbackGET(t, src.URL(), map[string]string{"Range": "bytes=2-5"})
	if resp.StatusCode != http.StatusPartialContent || body != "2345" {
		t.Fatalf("range -> %d %q", resp.StatusCode, body)
	}
	// Each source has its own token.
	other, err := serveDecryptedMount(b, "Media", "a.mkv", "")
	if err != nil {
		t.Fatal(err)
	}
	defer other.Close()
	if other.token == src.token || other.URL() == src.URL() {
		t.Fatal("two sources share a token/port")
	}
}

func TestDecryptedSourceErrorMapping(t *testing.T) {
	b, fsys, _ := newEncMount(t, map[string][]byte{"a.mkv": []byte("x")})
	missing, err := serveDecryptedMount(b, "Media", "gone.mkv", "")
	if err != nil {
		t.Fatal(err)
	}
	defer missing.Close()
	if resp, _ := loopbackGET(t, missing.URL(), nil); resp.StatusCode != http.StatusNotFound {
		t.Fatalf("missing -> %d, want 404", resp.StatusCode)
	}
	fsys.failOpen = true
	if resp, body := loopbackGET(t, missing.URL(), nil); resp.StatusCode != http.StatusInternalServerError || strings.Contains(body, "crypto:") {
		t.Fatalf("failing store -> %d %q, want a generic 500", resp.StatusCode, body)
	}
}

func TestDecryptedSourceCloseStopsServingAndIsNilSafe(t *testing.T) {
	b, _, _ := newEncMount(t, map[string][]byte{"a.mkv": []byte("x")})
	src, err := serveDecryptedMount(b, "Media", "a.mkv", "")
	if err != nil {
		t.Fatal(err)
	}
	if resp, _ := loopbackGET(t, src.URL(), nil); resp.StatusCode != http.StatusOK {
		t.Fatalf("status = %d", resp.StatusCode)
	}
	src.Close()
	if resp, err := http.Get(src.URL()); err == nil {
		_ = resp.Body.Close()
		t.Fatal("source still serving after Close")
	}
	var nilSrc *decryptedSource
	nilSrc.Close()
	(&decryptedSource{}).Close()
	noRelease()
}

func TestProbeSourceErrors(t *testing.T) {
	b, _, _ := newEncMount(t, nil)
	// Unknown mount is not "encrypted": ResolvePath fails and nothing is served.
	path, closeFn, err := probeSource(b, "Nope", "a.mkv", "")
	if err == nil || path != "" {
		t.Fatalf("path=%q err=%v", path, err)
	}
	closeFn()
	// Encrypted source for a user: the URL is loopback and closes cleanly.
	url, closeFn, err := probeSource(b, "Media", "a.mkv", "alice")
	if err != nil || !strings.HasPrefix(url, "http://127.0.0.1:") {
		t.Fatalf("url=%q err=%v", url, err)
	}
	closeFn()
}

func TestLocalFileEncryptedErrorsAndHeaders(t *testing.T) {
	b, fsys, _ := newEncMount(t, map[string][]byte{
		"a.mkv":    []byte("0123456789"),
		"evil.svg": []byte("<svg onload=alert(1)>"),
	})
	reg := localstream.NewRegistry(1)
	r := gin.New()
	r.Use(withClaims(&auth.Claims{UserID: 1, Username: "alice", Role: auth.RoleUser}))
	r.GET("/file", LocalFile(b, reg, nil))

	if w := hgBGET(t, r, "/file?mount=Media&path=gone.mkv"); w.Code != http.StatusNotFound {
		t.Fatalf("missing: %d", w.Code)
	}
	if w := hgBGET(t, r, "/file?mount=Media&path=..%2Fx.mkv"); w.Code != http.StatusBadRequest {
		t.Fatalf("traversal: %d", w.Code)
	}
	// Active content is forced to download even when decrypted.
	w := hgBGET(t, r, "/file?mount=Media&path=evil.svg")
	if w.Code != http.StatusOK || !strings.HasPrefix(w.Header().Get("Content-Disposition"), "attachment") ||
		w.Header().Get("X-Content-Type-Options") != "nosniff" {
		t.Fatalf("svg: %d headers=%v", w.Code, w.Header())
	}
	// Metered session path (registry present) still serves Range from plaintext.
	req, _ := http.NewRequest(http.MethodGet, "/file?mount=Media&path=a.mkv", nil)
	req.Header.Set("Range", "bytes=3-6")
	rec := newRecorder()
	r.ServeHTTP(rec, req)
	if rec.Code != http.StatusPartialContent || rec.Body.String() != "3456" {
		t.Fatalf("range: %d %q", rec.Code, rec.Body.String())
	}
	fsys.mu.Lock()
	fsys.failOpen = true
	fsys.mu.Unlock()
	if w := hgBGET(t, r, "/file?mount=Media&path=a.mkv"); w.Code != http.StatusInternalServerError {
		t.Fatalf("failing store: %d %s", w.Code, w.Body.String())
	}
}

func newRecorder() *httptest.ResponseRecorder { return httptest.NewRecorder() }
