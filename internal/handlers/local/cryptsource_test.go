package local

import (
	"bytes"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"

	"github.com/gin-gonic/gin"

	"github.com/lgldsilva/jackui/internal/config"
	lb "github.com/lgldsilva/jackui/internal/local"
)

// cryptReader adapts bytes.Reader to io.ReadSeekCloser.
type cryptReader struct{ *bytes.Reader }

func (cryptReader) Close() error { return nil }

// cryptStub serves fixed plaintext for any path.
type cryptStub struct {
	data  []byte
	opens int
}

func (c *cryptStub) OpenRead(string) (io.ReadSeekCloser, int64, error) {
	c.opens++
	return cryptReader{bytes.NewReader(c.data)}, int64(len(c.data)), nil
}

func (c *cryptStub) EnsurePath(abs string, _ bool) (string, error) { return abs, nil }

func (c *cryptStub) WriteFile(string, []byte) error { return nil }

func (c *cryptStub) List(string) ([]lb.CryptoEntry, error) {
	return []lb.CryptoEntry{{Name: "a.mkv", Size: int64(len(c.data))}}, nil
}

func encryptedBrowser(t *testing.T, data []byte) (*lb.Browser, *cryptStub) {
	t.Helper()
	b := lb.NewBrowser([]config.ExternalMount{{Name: "Media", Path: t.TempDir(), Encrypt: true}})
	stub := &cryptStub{data: data}
	b.SetCrypto(stub)
	return b, stub
}

func TestLocalFileEncryptedServesPlaintext(t *testing.T) {
	gin.SetMode(gin.TestMode)
	payload := []byte("0123456789abcdef")
	b, stub := encryptedBrowser(t, payload)
	router := gin.New()
	router.GET("/api/local/file", LocalFile(b, nil, nil))

	req := httptest.NewRequest("GET", "/api/local/file?mount=Media&path=a.mkv", nil)
	w := httptest.NewRecorder()
	router.ServeHTTP(w, req)
	if w.Code != http.StatusOK {
		t.Fatalf("status = %d, body %s", w.Code, w.Body.String())
	}
	if !bytes.Equal(w.Body.Bytes(), payload) {
		t.Fatalf("body = %q", w.Body.Bytes())
	}
	// Range is honoured against the plaintext length.
	req = httptest.NewRequest("GET", "/api/local/file?mount=Media&path=a.mkv", nil)
	req.Header.Set("Range", "bytes=4-7")
	w = httptest.NewRecorder()
	router.ServeHTTP(w, req)
	if w.Code != http.StatusPartialContent {
		t.Fatalf("range status = %d, body %s", w.Code, w.Body.String())
	}
	if got := w.Body.Bytes(); string(got) != "4567" {
		t.Fatalf("range body = %q", got)
	}
	if stub.opens < 2 {
		t.Fatalf("decrypted opens = %d", stub.opens)
	}
}

func TestProbeSourceUsesLoopbackForEncrypted(t *testing.T) {
	payload := []byte("probe-me")
	b, _ := encryptedBrowser(t, payload)
	url, closeFn, err := probeSource(b, "Media", "a.mkv", "")
	if err != nil {
		t.Fatalf("probeSource: %v", err)
	}
	defer closeFn()
	resp, err := http.Get(url)
	if err != nil {
		t.Fatalf("GET loopback: %v", err)
	}
	defer resp.Body.Close()
	body, _ := io.ReadAll(resp.Body)
	if resp.StatusCode != http.StatusOK || !bytes.Equal(body, payload) {
		t.Fatalf("loopback = %d %q", resp.StatusCode, body)
	}
}

func TestProbeSourcePlaintextUsesPath(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "a.mkv"), []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	b := lb.NewBrowser([]config.ExternalMount{{Name: "Media", Path: dir}})
	path, closeFn, err := probeSource(b, "Media", "a.mkv", "")
	if err != nil {
		t.Fatal(err)
	}
	defer closeFn()
	if path != filepath.Join(dir, "a.mkv") {
		t.Fatalf("probe path = %q", path)
	}
}
