package local

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/gin-gonic/gin"

	"github.com/lgldsilva/jackui/internal/auth"
	"github.com/lgldsilva/jackui/internal/config"
	lb "github.com/lgldsilva/jackui/internal/local"
	"github.com/lgldsilva/jackui/internal/localcache"
	"github.com/lgldsilva/jackui/internal/transfer"
)

func TestWriteTextEncryptedMount(t *testing.T) {
	b, fsys, root := newEncMount(t, map[string][]byte{"old.txt": []byte("v1")})
	h := LocalWriteText(b, nil)
	put := func(req writeTextReq, admin bool) *httptest.ResponseRecorder {
		return invokeJSONHandler(t, h, http.MethodPut, "/api/local/text", req, admin)
	}

	w := put(writeTextReq{Mount: "Media", Path: "d/new.txt", Content: "sealed"}, true)
	if w.Code != http.StatusOK || !strings.Contains(w.Body.String(), `"size":6`) {
		t.Fatalf("create: %d %s", w.Code, w.Body.String())
	}
	if string(fsys.written["d/new.txt"]) != "sealed" {
		t.Fatalf("crypto layer got %v", fsys.written)
	}
	assertNoDiskWrites(t, root)

	if w := put(writeTextReq{Mount: "Media", Path: "old.txt", Content: "v2"}, true); w.Code != http.StatusOK {
		t.Fatalf("overwrite: %d %s", w.Code, w.Body.String())
	}
	if string(fsys.written["old.txt"]) != "v2" {
		t.Fatalf("overwrite not routed: %v", fsys.written)
	}
	// createOnly refuses an existing encrypted file and never writes.
	delete(fsys.written, "old.txt")
	if w := put(writeTextReq{Mount: "Media", Path: "old.txt", Content: "v3", CreateOnly: true}, true); w.Code != http.StatusConflict {
		t.Fatalf("createOnly existing: %d %s", w.Code, w.Body.String())
	}
	if _, wrote := fsys.written["old.txt"]; wrote {
		t.Fatal("createOnly overwrote an existing file")
	}
	if w := put(writeTextReq{Mount: "Media", Path: "fresh.txt", Content: "x", CreateOnly: true}, true); w.Code != http.StatusOK {
		t.Fatalf("createOnly new: %d %s", w.Code, w.Body.String())
	}
	// Optimistic concurrency is not supported: refused, not silently ignored.
	if w := put(writeTextReq{Mount: "Media", Path: "old.txt", Content: "x", ExpectedModTime: time.Now().Format(time.RFC3339Nano)}, true); w.Code != http.StatusConflict {
		t.Fatalf("expectedModTime: %d %s", w.Code, w.Body.String())
	}
	// Non-admin outside "Meus downloads" cannot write at all.
	if w := put(writeTextReq{Mount: "Media", Path: "x.txt", Content: "x"}, false); w.Code != http.StatusForbidden {
		t.Fatalf("non-admin: %d", w.Code)
	}
	// A crypto failure is a generic 500: no internal detail reaches the client.
	fsys.failWrite = true
	w = put(writeTextReq{Mount: "Media", Path: "boom.txt", Content: "x"}, true)
	if w.Code != http.StatusInternalServerError || strings.Contains(w.Body.String(), "crypto:") {
		t.Fatalf("failing write: %d %s", w.Code, w.Body.String())
	}
	assertNoDiskWrites(t, root)
}

func TestWriteTextEncryptedHiddenCurtain(t *testing.T) {
	b, fsys, _ := newEncMount(t, map[string][]byte{})
	s, fav := newCurtainStreamer(t)
	if err := fav.SetLocalPathHidden(context.Background(), 1, "Media", "secret", true); err != nil {
		t.Fatal(err)
	}
	w := invokeJSONHandler(t, LocalWriteText(b, s), http.MethodPut, "/api/local/text",
		writeTextReq{Mount: "Media", Path: "secret/a.txt", Content: "x"}, true)
	if w.Code != http.StatusNotFound {
		t.Fatalf("hidden write status = %d, want 404 (%s)", w.Code, w.Body.String())
	}
	if len(fsys.written) != 0 {
		t.Fatalf("hidden path was written: %v", fsys.written)
	}
	w = invokeJSONHandler(t, LocalMkdir(b, s), http.MethodPost, "/api/local/mkdir",
		map[string]any{"mount": "Media", "parentPath": "secret", "name": "sub"}, true)
	if w.Code != http.StatusNotFound || len(fsys.ensured) != 0 {
		t.Fatalf("hidden mkdir status = %d ensured=%v", w.Code, fsys.ensured)
	}
}

func TestMkdirEncryptedMount(t *testing.T) {
	b, fsys, root := newEncMount(t, nil)
	h := LocalMkdir(b, nil)
	w := invokeJSONHandler(t, h, http.MethodPost, "/api/local/mkdir",
		map[string]any{"mount": "Media", "parentPath": "shows", "name": "S01"}, true)
	if w.Code != http.StatusCreated || !strings.Contains(w.Body.String(), `"path":"shows/S01"`) {
		t.Fatalf("mkdir: %d %s", w.Code, w.Body.String())
	}
	if dir, ok := fsys.ensured["shows/S01"]; !ok || !dir {
		t.Fatalf("EnsurePath not asked for a directory: %v", fsys.ensured)
	}
	assertNoDiskWrites(t, root)

	fsys.failEnsure = true
	w = invokeJSONHandler(t, h, http.MethodPost, "/api/local/mkdir",
		map[string]any{"mount": "Media", "name": "x"}, true)
	if w.Code != http.StatusInternalServerError {
		t.Fatalf("failing ensure: %d", w.Code)
	}
	// No key store: refuse (the protected tree must never get a plaintext dir).
	b.SetCrypto(nil)
	w = invokeJSONHandler(t, h, http.MethodPost, "/api/local/mkdir",
		map[string]any{"mount": "Media", "name": "x"}, true)
	if w.Code != http.StatusInternalServerError {
		t.Fatalf("no key store: %d", w.Code)
	}
	assertNoDiskWrites(t, root)
}

func TestWriteTextEncryptedUserScope(t *testing.T) {
	gin.SetMode(gin.TestMode)
	root := t.TempDir()
	b := lb.NewBrowser([]config.ExternalMount{{Name: "Media", Path: root, Encrypt: true, UserSubpath: true}})
	fsys := newEncFS(root, map[string][]byte{})
	b.SetCrypto(fsys)
	r := gin.New()
	r.Use(withClaims(&auth.Claims{UserID: 1, Username: "alice", Role: auth.RoleAdmin}))
	r.PUT("/text", LocalWriteText(b, nil))
	body, _ := jsonBody(writeTextReq{Mount: "Media", Path: "n.txt", Content: "x"})
	w := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodPut, "/text", body)
	req.Header.Set("Content-Type", "application/json")
	r.ServeHTTP(w, req)
	if w.Code != http.StatusOK {
		t.Fatalf("status = %d: %s", w.Code, w.Body.String())
	}
	if _, ok := fsys.written["alice/n.txt"]; !ok || len(fsys.written) != 1 {
		t.Fatalf("write landed outside the user's namespace: %v", fsys.written)
	}
}

func jsonBody(v any) (*bytes.Buffer, error) {
	var buf bytes.Buffer
	err := json.NewEncoder(&buf).Encode(v)
	return &buf, err
}

// Every write endpoint that still works on raw paths must answer 409 on an
// encrypted mount, before touching either the disk or the crypto layer.
func TestRawWriteEndpointsRefuseEncryptedMount(t *testing.T) {
	b, fsys, root := newEncMount(t, map[string][]byte{"a.mkv": []byte("x")})
	if err := os.MkdirAll(filepath.Join(root, "x"), 0o755); err != nil {
		t.Fatal(err)
	}
	cases := []struct {
		name, method, route string
		h                   gin.HandlerFunc
		body                any
	}{
		{"duplicates delete", http.MethodPost, "/api/local/duplicates/delete", LocalDuplicatesDelete(b, nil, nil),
			map[string]any{"mount": "Media", "paths": []string{"a.mkv"}}},
		{"rename", http.MethodPost, "/api/local/rename", LocalRename(b, nil, nil),
			renameEntryReq{Mount: "Media", Path: "a.mkv", NewName: "b.mkv"}},
		{"promote", http.MethodPost, "/api/local/promote", LocalPromote(LocalPromoteDeps{Browser: b, SharedDir: t.TempDir()}),
			map[string]any{"mount": "Media", "paths": []string{"a.mkv"}}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			w := invokeJSONHandler(t, tc.h, tc.method, tc.route, tc.body, true)
			if w.Code != http.StatusConflict {
				t.Fatalf("status = %d, want 409 (%s)", w.Code, w.Body.String())
			}
		})
	}
	t.Run("delete", func(t *testing.T) {
		r := gin.New()
		r.Use(withClaims(&auth.Claims{UserID: 1, Username: "alice", Role: auth.RoleAdmin}))
		r.DELETE("/del", LocalDelete(b, nil, nil))
		w := httptest.NewRecorder()
		r.ServeHTTP(w, httptest.NewRequest(http.MethodDelete, "/del?mount=Media&path=a.mkv", nil))
		if w.Code != http.StatusConflict {
			t.Fatalf("status = %d, want 409 (%s)", w.Code, w.Body.String())
		}
	})
	if fsys.openCount() != 0 || len(fsys.written) != 0 {
		t.Fatal("a refused write reached the crypto layer")
	}
	if _, err := os.Stat(filepath.Join(root, "x")); err != nil {
		t.Fatal(err)
	}
}

func TestUploadEncryptedMountRefused(t *testing.T) {
	b, fsys, root := newEncMount(t, nil)
	r := gin.New()
	r.Use(withClaims(&auth.Claims{UserID: 1, Username: "alice", Role: auth.RoleAdmin}))
	r.POST("/up", LocalUpload(b, 1<<20))
	post := func(url string) *httptest.ResponseRecorder {
		w := httptest.NewRecorder()
		r.ServeHTTP(w, httptest.NewRequest(http.MethodPost, url, strings.NewReader("")))
		return w
	}
	if w := post("/up?mount=Media&path=d"); w.Code != http.StatusConflict {
		t.Fatalf("encrypted upload status = %d, want 409 (%s)", w.Code, w.Body.String())
	}
	if w := post("/up?path=d"); w.Code != http.StatusBadRequest {
		t.Fatalf("missing mount status = %d, want 400", w.Code)
	}
	if w := post("/up?mount=Nope&path=d"); w.Code != http.StatusForbidden {
		t.Fatalf("unknown mount status = %d, want 403", w.Code)
	}
	if fsys.openCount() != 0 || len(fsys.ensured) != 0 {
		t.Fatal("a refused upload reached the crypto layer")
	}
	assertNoDiskWrites(t, root)
	// A non-admin is stopped by the write gate before the encryption check.
	user := gin.New()
	user.Use(withClaims(&auth.Claims{UserID: 2, Username: "bob", Role: auth.RoleUser}))
	user.POST("/up", LocalUpload(b, 1<<20))
	w := httptest.NewRecorder()
	user.ServeHTTP(w, httptest.NewRequest(http.MethodPost, "/up?mount=Media&path=d", strings.NewReader("")))
	if w.Code != http.StatusForbidden {
		t.Fatalf("non-admin status = %d, want 403", w.Code)
	}
}

func TestLocalCacheEncryptedMount(t *testing.T) {
	b, fsys, root := newEncMount(t, map[string][]byte{"a.mkv": []byte("x")})
	cache, err := localcache.New(t.TempDir(), 1)
	if err != nil {
		t.Fatal(err)
	}
	defer cache.Close()
	r := gin.New()
	r.Use(withClaims(&auth.Claims{UserID: 1, Username: "alice", Role: auth.RoleAdmin}))
	r.POST("/cache", LocalCacheStart(b, cache))
	r.POST("/cf", LocalCacheFolder(b, cache, nil))

	w := httptest.NewRecorder()
	r.ServeHTTP(w, httptest.NewRequest(http.MethodPost, "/cache?mount=Media&path=a.mkv", nil))
	if w.Code != http.StatusConflict {
		t.Fatalf("cache start status = %d, want 409 (%s)", w.Code, w.Body.String())
	}
	w = httptest.NewRecorder()
	r.ServeHTTP(w, httptest.NewRequest(http.MethodPost, "/cf?mount=Media", nil))
	if w.Code != http.StatusOK || !strings.Contains(w.Body.String(), `"queued":0`) || !strings.Contains(w.Body.String(), `"cacheable":false`) {
		t.Fatalf("cache folder = %d %s", w.Code, w.Body.String())
	}
	// Nothing about an encrypted file may be enqueued or opened for caching.
	if fsys.openCount() != 0 {
		t.Fatal("cache handlers opened the decrypted view")
	}
	assertNoDiskWrites(t, root)
	// The cache being disabled still wins over the encryption answer.
	off := gin.New()
	off.POST("/cache", LocalCacheStart(b, nil))
	w = httptest.NewRecorder()
	off.ServeHTTP(w, httptest.NewRequest(http.MethodPost, "/cache?mount=Media&path=a.mkv", nil))
	if w.Code != http.StatusServiceUnavailable {
		t.Fatalf("disabled cache status = %d, want 503", w.Code)
	}
}

// A plaintext file must never be moved INTO an encrypted mount: the rename
// would drop raw plaintext into the protected tree.
func TestMoveIntoEncryptedMountRefused(t *testing.T) {
	b, _, root := newEncMount(t, nil)
	plain := b.MountsFor("")
	var plainRoot string
	for _, m := range plain {
		if m.Name == "Plain" {
			plainRoot = m.Path
		}
	}
	if plainRoot == "" {
		t.Fatal("plain mount root not found")
	}
	if err := os.WriteFile(filepath.Join(plainRoot, "secret.mkv"), []byte("PLAINTEXT"), 0o644); err != nil {
		t.Fatal(err)
	}
	tr := transfer.New()
	w := invokeMove(t, LocalMoveEntry(b, nil, nil, tr), http.MethodPost, "/api/local/move",
		`{"srcMount":"Plain","srcPath":"secret.mkv","dstMount":"Media","dstPath":""}`)
	if w.Code == http.StatusAccepted {
		deadline := time.Now().Add(2 * time.Second)
		for time.Now().Before(deadline) {
			if ents, _ := os.ReadDir(root); len(ents) > 0 {
				break
			}
			<-time.After(5 * time.Millisecond)
		}
		if ents, _ := os.ReadDir(root); len(ents) > 0 {
			t.Fatalf("regression: LocalMoveEntry (local_move.go:24-87) has no abortIfEncryptedMountWrite: a "+
				"plaintext file moved into an encrypted mount lands RAW in its protected tree (%v), "+
				"violating the never-plaintext-into-encrypted invariant (T031 pending but the route is live)", ents)
		}
	}
	if w.Code != http.StatusConflict {
		t.Fatalf("move into encrypted mount: status = %d, want 409 (%s)", w.Code, w.Body.String())
	}
	assertNoDiskWrites(t, root)
}
