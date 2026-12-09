package handlers

import (
	"archive/tar"
	"bytes"
	"errors"
	"io"
	"io/fs"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/gin-gonic/gin"

	"github.com/lgldsilva/jackui/internal/auth"
	"github.com/lgldsilva/jackui/internal/config"
	"github.com/lgldsilva/jackui/internal/local"
)

// memCrypto is a path-aware fake key store: plaintext lives in memory keyed by
// the path relative to the mount root; nothing is ever written to disk.
type memCrypto struct {
	root  string
	files map[string][]byte
}

type memReader struct{ *bytes.Reader }

func (memReader) Close() error { return nil }

func (m *memCrypto) OpenRead(abs string) (io.ReadSeekCloser, int64, error) {
	rel, _ := filepath.Rel(m.root, abs)
	data, ok := m.files[filepath.ToSlash(rel)]
	if !ok {
		return nil, 0, &fs.PathError{Op: "open", Path: abs, Err: fs.ErrNotExist}
	}
	return memReader{bytes.NewReader(data)}, int64(len(data)), nil
}

func (m *memCrypto) EnsurePath(abs string, _ bool) (string, error) { return abs, nil }
func (m *memCrypto) WriteFile(string, []byte) error                { return errors.New("read-only") }
func (m *memCrypto) List(string) ([]local.CryptoEntry, error)      { return nil, nil }

func tarBytes(t *testing.T, files map[string]string) []byte {
	t.Helper()
	var buf bytes.Buffer
	tw := tar.NewWriter(&buf)
	for name, body := range files {
		if err := tw.WriteHeader(&tar.Header{Name: name, Mode: 0o644, Size: int64(len(body)), Typeflag: tar.TypeReg}); err != nil {
			t.Fatal(err)
		}
		if _, err := tw.Write([]byte(body)); err != nil {
			t.Fatal(err)
		}
	}
	if err := tw.Close(); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

func zipBytes(t *testing.T, files map[string][]byte) []byte {
	t.Helper()
	p := filepath.Join(t.TempDir(), "x.zip")
	writeZipFile(t, p, files)
	data, err := os.ReadFile(p)
	if err != nil {
		t.Fatal(err)
	}
	return data
}

func encPreviewRouter(t *testing.T, files map[string][]byte, userSubpath bool) (*gin.Engine, string, *local.Browser) {
	t.Helper()
	gin.SetMode(gin.TestMode)
	root := t.TempDir()
	b := local.NewBrowser([]config.ExternalMount{{Name: "Media", Path: root, Encrypt: true, UserSubpath: userSubpath}})
	b.SetCrypto(&memCrypto{root: root, files: files})
	d := PreviewDeps{Local: b}
	r := gin.New()
	r.Use(func(c *gin.Context) {
		c.Set("auth.claims", &auth.Claims{UserID: 1, Username: "alice", Role: auth.RoleUser})
		c.Next()
	})
	r.GET("/api/preview/archive", PreviewArchiveList(d))
	r.GET("/api/preview/archive/entry", PreviewArchiveEntry(d))
	r.GET("/api/preview/comic", PreviewComicManifest(d))
	r.GET("/api/preview/comic/page", PreviewComicPage(d))
	return r, root, b
}

func TestPreviewEncryptedZipRandomAccess(t *testing.T) {
	r, root, _ := encPreviewRouter(t, map[string][]byte{
		"files.zip": zipBytes(t, map[string][]byte{"readme.nfo": []byte("decrypted nfo"), "art/img.png": []byte("png")}),
		"c.cbz":     zipBytes(t, map[string][]byte{"p2.jpg": []byte("two"), "p10.jpg": []byte("ten")}),
	}, false)

	w := previewGET(r, "/api/preview/archive?mount=Media&path=files.zip")
	if w.Code != http.StatusOK || !strings.Contains(w.Body.String(), "readme.nfo") || !strings.Contains(w.Body.String(), `"format":"zip"`) {
		t.Fatalf("list: %d %s", w.Code, w.Body.String())
	}
	w = previewGET(r, "/api/preview/archive/entry?mount=Media&path=files.zip&name=readme.nfo")
	if w.Code != http.StatusOK || w.Body.String() != "decrypted nfo" {
		t.Fatalf("entry: %d %q", w.Code, w.Body.String())
	}
	w = previewGET(r, "/api/preview/comic?mount=Media&path=c.cbz")
	if w.Code != http.StatusOK || strings.Index(w.Body.String(), "p2.jpg") > strings.Index(w.Body.String(), "p10.jpg") {
		t.Fatalf("comic manifest: %d %s", w.Code, w.Body.String())
	}
	w = previewGET(r, "/api/preview/comic/page?mount=Media&path=c.cbz&name=p2.jpg")
	if w.Code != http.StatusOK || w.Body.String() != "two" {
		t.Fatalf("comic page: %d %q", w.Code, w.Body.String())
	}
	if ents, _ := os.ReadDir(root); len(ents) != 0 {
		t.Fatalf("preview touched the protected tree: %v", ents)
	}
}

// A tar is read sequentially: OpenSeq must rewind the SAME decrypted handle.
func TestPreviewEncryptedTarSequentialRewinds(t *testing.T) {
	r, _, _ := encPreviewRouter(t, map[string][]byte{
		"a.tar": tarBytes(t, map[string]string{"one.txt": "first", "two.txt": "second"}),
	}, false)
	for i := 0; i < 2; i++ { // second pass proves the rewind, not a fresh handle
		w := previewGET(r, "/api/preview/archive?mount=Media&path=a.tar")
		if w.Code != http.StatusOK || !strings.Contains(w.Body.String(), "one.txt") || !strings.Contains(w.Body.String(), "two.txt") {
			t.Fatalf("pass %d list: %d %s", i, w.Code, w.Body.String())
		}
	}
	w := previewGET(r, "/api/preview/archive/entry?mount=Media&path=a.tar&name=two.txt")
	if w.Code != http.StatusOK || w.Body.String() != "second" {
		t.Fatalf("entry: %d %q", w.Code, w.Body.String())
	}
}

func TestPreviewEncryptedUserScopeAndAccess(t *testing.T) {
	r, _, b := encPreviewRouter(t, map[string][]byte{
		"alice/mine.zip": zipBytes(t, map[string][]byte{"a.txt": []byte("alice")}),
		"bob/his.zip":    zipBytes(t, map[string][]byte{"a.txt": []byte("bob")}),
	}, true)
	if w := previewGET(r, "/api/preview/archive?mount=Media&path=mine.zip"); w.Code != http.StatusOK {
		t.Fatalf("own archive: %d %s", w.Code, w.Body.String())
	}
	// The path is scoped to the caller's namespace: bob's archive is not reachable.
	w := previewGET(r, "/api/preview/archive?mount=Media&path=his.zip")
	if w.Code == http.StatusOK || strings.Contains(w.Body.String(), "a.txt") {
		t.Fatalf("crossed into another user's namespace: %d %s", w.Code, w.Body.String())
	}
	w = previewGET(r, "/api/preview/archive?mount=Media&path=..%2Fbob%2Fhis.zip")
	if w.Code == http.StatusOK {
		t.Fatalf("traversal into another namespace: %d", w.Code)
	}
	// Without a key store nothing can be read, and never as ciphertext.
	b.SetCrypto(nil)
	w = previewGET(r, "/api/preview/archive?mount=Media&path=mine.zip")
	if w.Code == http.StatusOK {
		t.Fatalf("no key store answered 200: %s", w.Body.String())
	}
}

func TestPreviewEncryptedMissingFileIsNotFound(t *testing.T) {
	r, _, _ := encPreviewRouter(t, map[string][]byte{}, false)
	w := previewGET(r, "/api/preview/archive?mount=Media&path=gone.zip")
	if w.Code != http.StatusNotFound {
		t.Fatalf("regression: a missing file on an encrypted mount answers %d, the plaintext path answers 404: "+
			"openEncryptedPreview (preview.go:150-155) maps EVERY OpenFileFor error to 500 instead of "+
			"404 for fs.ErrNotExist (cf. cryptsource.go serveEncryptedFile)", w.Code)
	}
}
