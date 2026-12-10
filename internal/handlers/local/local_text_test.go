package local

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/lgldsilva/jackui/internal/config"
	lb "github.com/lgldsilva/jackui/internal/local"
)

func invokeJSONHandler(t *testing.T, h gin.HandlerFunc, method, target string, body any, isAdmin bool) *httptest.ResponseRecorder {
	t.Helper()
	gin.SetMode(gin.TestMode)
	r := gin.New()
	r.Use(func(c *gin.Context) {
		setAuth(c, 1, isAdmin)
		c.Next()
	})
	r.Handle(method, target, h)

	var buf bytes.Buffer
	if body != nil {
		if err := json.NewEncoder(&buf).Encode(body); err != nil {
			t.Fatal(err)
		}
	}
	req := httptest.NewRequest(method, target, &buf)
	req.Header.Set("Content-Type", "application/json")
	w := httptest.NewRecorder()
	r.ServeHTTP(w, req)
	return w
}

func TestLocalMkdir_CRUDAndGuards(t *testing.T) {
	dir := t.TempDir()
	b := lb.NewBrowser([]config.ExternalMount{{Name: "Data", Path: dir}, {Name: "Meus downloads", Path: dir}})

	// Happy path (admin)
	w := invokeJSONHandler(t, LocalMkdir(b, nil), http.MethodPost, "/api/local/mkdir",
		map[string]any{"mount": "Data", "parentPath": "", "name": "Notes"}, true)
	if w.Code != http.StatusCreated {
		t.Fatalf("status = %d, want 201 (%s)", w.Code, w.Body.String())
	}
	if st, err := os.Stat(filepath.Join(dir, "Notes")); err != nil || !st.IsDir() {
		t.Fatalf("expected Notes dir on disk: %v", err)
	}

	// Duplicate returns 409
	w = invokeJSONHandler(t, LocalMkdir(b, nil), http.MethodPost, "/api/local/mkdir",
		map[string]any{"mount": "Data", "parentPath": "", "name": "Notes"}, true)
	if w.Code != http.StatusConflict {
		t.Fatalf("duplicate status = %d, want 409", w.Code)
	}

	// Traversal / slash rejected with 400
	for _, bad := range []string{"../escape", "a/b", "..", "."} {
		w = invokeJSONHandler(t, LocalMkdir(b, nil), http.MethodPost, "/api/local/mkdir",
			map[string]any{"mount": "Data", "parentPath": "", "name": bad}, true)
		if w.Code != http.StatusBadRequest {
			t.Fatalf("bad name %q: status = %d, want 400", bad, w.Code)
		}
	}

	// Non-admin rejected on read-only mount
	w = invokeJSONHandler(t, LocalMkdir(b, nil), http.MethodPost, "/api/local/mkdir",
		map[string]any{"mount": "Data", "parentPath": "", "name": "Denied"}, false)
	if w.Code != http.StatusForbidden {
		t.Fatalf("non-admin on Data: status = %d, want 403", w.Code)
	}

	// Non-admin allowed on "Meus downloads"
	w = invokeJSONHandler(t, LocalMkdir(b, nil), http.MethodPost, "/api/local/mkdir",
		map[string]any{"mount": "Meus downloads", "parentPath": "", "name": "UserDir"}, false)
	if w.Code != http.StatusCreated {
		t.Fatalf("non-admin on Meus downloads: status = %d, want 201 (%s)", w.Code, w.Body.String())
	}
}

func TestLocalWriteText_CRUDConcurrencyAndLimits(t *testing.T) {
	dir := t.TempDir()
	b := lb.NewBrowser([]config.ExternalMount{{Name: "Data", Path: dir}})

	// Create new markdown file
	w := invokeJSONHandler(t, LocalWriteText(b, nil), http.MethodPut, "/api/local/text",
		map[string]any{"mount": "Data", "path": "doc.md", "content": "# Hello\n", "createOnly": true}, true)
	if w.Code != http.StatusOK {
		t.Fatalf("create status = %d, want 200 (%s)", w.Code, w.Body.String())
	}
	var resp struct {
		Path    string `json:"path"`
		Size    int64  `json:"size"`
		ModTime string `json:"modTime"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &resp); err != nil {
		t.Fatal(err)
	}
	if resp.Size != 8 || resp.ModTime == "" {
		t.Fatalf("unexpected response: %+v", resp)
	}

	// createOnly on existing returns 409
	w = invokeJSONHandler(t, LocalWriteText(b, nil), http.MethodPut, "/api/local/text",
		map[string]any{"mount": "Data", "path": "doc.md", "content": "x", "createOnly": true}, true)
	if w.Code != http.StatusConflict {
		t.Fatalf("createOnly conflict status = %d, want 409", w.Code)
	}

	// Update with matching expectedModTime succeeds
	w = invokeJSONHandler(t, LocalWriteText(b, nil), http.MethodPut, "/api/local/text",
		map[string]any{"mount": "Data", "path": "doc.md", "content": "# Updated\n", "expectedModTime": resp.ModTime}, true)
	if w.Code != http.StatusOK {
		t.Fatalf("update status = %d, want 200 (%s)", w.Code, w.Body.String())
	}

	// Update with stale expectedModTime returns 409
	stale := time.Now().Add(-2 * time.Hour).UTC().Format(time.RFC3339Nano)
	w = invokeJSONHandler(t, LocalWriteText(b, nil), http.MethodPut, "/api/local/text",
		map[string]any{"mount": "Data", "path": "doc.md", "content": "clobber", "expectedModTime": stale}, true)
	if w.Code != http.StatusConflict {
		t.Fatalf("stale modTime status = %d, want 409", w.Code)
	}

	// Oversize (>2 MiB) rejected with 413
	huge := strings.Repeat("a", maxEditableTextBytes+1)
	w = invokeJSONHandler(t, LocalWriteText(b, nil), http.MethodPut, "/api/local/text",
		map[string]any{"mount": "Data", "path": "big.txt", "content": huge}, true)
	if w.Code != http.StatusRequestEntityTooLarge {
		t.Fatalf("oversize status = %d, want 413", w.Code)
	}

	// Traversal rejected with 400
	w = invokeJSONHandler(t, LocalWriteText(b, nil), http.MethodPut, "/api/local/text",
		map[string]any{"mount": "Data", "path": "../escape.txt", "content": "no"}, true)
	if w.Code != http.StatusBadRequest {
		t.Fatalf("traversal status = %d, want 400", w.Code)
	}

	// Non-admin on read-only mount rejected with 403
	w = invokeJSONHandler(t, LocalWriteText(b, nil), http.MethodPut, "/api/local/text",
		map[string]any{"mount": "Data", "path": "doc.md", "content": "nope"}, false)
	if w.Code != http.StatusForbidden {
		t.Fatalf("non-admin status = %d, want 403", w.Code)
	}

	// Malformed expectedModTime returns 400
	w = invokeJSONHandler(t, LocalWriteText(b, nil), http.MethodPut, "/api/local/text",
		map[string]any{"mount": "Data", "path": "doc.md", "content": "ok", "expectedModTime": "not-a-date"}, true)
	if w.Code != http.StatusBadRequest {
		t.Fatalf("bad modTime status = %d, want 400", w.Code)
	}

	// Missing mount/path returns 400
	w = invokeJSONHandler(t, LocalWriteText(b, nil), http.MethodPut, "/api/local/text",
		map[string]any{"mount": "", "path": "doc.md", "content": "ok"}, true)
	if w.Code != http.StatusBadRequest {
		t.Fatalf("missing mount status = %d, want 400", w.Code)
	}

	// Writing to a directory path returns 400
	if err := os.Mkdir(filepath.Join(dir, "adir"), 0o755); err != nil {
		t.Fatal(err)
	}
	w = invokeJSONHandler(t, LocalWriteText(b, nil), http.MethodPut, "/api/local/text",
		map[string]any{"mount": "Data", "path": "adir", "content": "ok"}, true)
	if w.Code != http.StatusBadRequest {
		t.Fatalf("write dir status = %d, want 400", w.Code)
	}

	// Missing parent directory returns 404
	w = invokeJSONHandler(t, LocalWriteText(b, nil), http.MethodPut, "/api/local/text",
		map[string]any{"mount": "Data", "path": "no-such-dir/doc.md", "content": "ok"}, true)
	if w.Code != http.StatusNotFound {
		t.Fatalf("missing parent status = %d, want 404", w.Code)
	}

	// Parent is a file returns 400
	w = invokeJSONHandler(t, LocalWriteText(b, nil), http.MethodPut, "/api/local/text",
		map[string]any{"mount": "Data", "path": "doc.md/child.txt", "content": "ok"}, true)
	if w.Code != http.StatusBadRequest {
		t.Fatalf("parent is file status = %d, want 400", w.Code)
	}

	// Mkdir nested inside existing folder + missing parent + missing fields
	w = invokeJSONHandler(t, LocalMkdir(b, nil), http.MethodPost, "/api/local/mkdir",
		map[string]any{"mount": "Data", "parentPath": "adir", "name": "nested"}, true)
	if w.Code != http.StatusCreated {
		t.Fatalf("nested mkdir status = %d, want 201", w.Code)
	}
	w = invokeJSONHandler(t, LocalMkdir(b, nil), http.MethodPost, "/api/local/mkdir",
		map[string]any{"mount": "Data", "parentPath": "ghost", "name": "sub"}, true)
	if w.Code != http.StatusNotFound {
		t.Fatalf("mkdir missing parent status = %d, want 404", w.Code)
	}
	w = invokeJSONHandler(t, LocalMkdir(b, nil), http.MethodPost, "/api/local/mkdir",
		map[string]any{"mount": "", "parentPath": "", "name": ""}, true)
	if w.Code != http.StatusBadRequest {
		t.Fatalf("mkdir empty fields status = %d, want 400", w.Code)
	}
}

func TestWriteEndpointsRefuseEncryptedMounts(t *testing.T) {
	gin.SetMode(gin.TestMode)
	b := lb.NewBrowser([]config.ExternalMount{{Name: "Media", Path: t.TempDir(), Encrypt: true}})
	w := invokeJSONHandler(t, LocalRename(b, nil, nil), http.MethodPost, "/api/local/rename",
		renameEntryReq{Mount: "Media", Path: "a.mkv", NewName: "b.mkv"}, true)
	if w.Code != http.StatusServiceUnavailable {
		t.Fatalf("rename status = %d, want 503; body: %s", w.Code, w.Body.String())
	}
}

func TestLocalWriteTextEncryptedMount(t *testing.T) {
	gin.SetMode(gin.TestMode)
	b := lb.NewBrowser([]config.ExternalMount{{Name: "Media", Path: t.TempDir(), Encrypt: true}})
	body := writeTextReq{Mount: "Media", Path: "note.txt", Content: "x"}
	// No key store: refuse, never write plaintext.
	w := invokeJSONHandler(t, LocalWriteText(b, nil), http.MethodPut, "/api/local/text", body, true)
	if w.Code != http.StatusServiceUnavailable {
		t.Fatalf("status = %d, want 503; body: %s", w.Code, w.Body.String())
	}
	if !strings.Contains(w.Body.String(), "encrypted") {
		t.Fatalf("body does not mention encryption: %s", w.Body.String())
	}
	// With the crypto layer the write is accepted and routed through it.
	stub := &cryptStub{}
	b.SetCrypto(stub)
	w = invokeJSONHandler(t, LocalWriteText(b, nil), http.MethodPut, "/api/local/text", body, true)
	if w.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200; body: %s", w.Code, w.Body.String())
	}
}
