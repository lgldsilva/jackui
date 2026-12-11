package handlers

import (
	"bytes"
	"context"
	"encoding/json"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"

	"github.com/gin-gonic/gin"
)

func importMultipart(t *testing.T, r *gin.Engine, content []byte, fields map[string]string) *httptest.ResponseRecorder {
	t.Helper()
	var buf bytes.Buffer
	mw := multipart.NewWriter(&buf)
	for k, v := range fields {
		if err := mw.WriteField(k, v); err != nil {
			t.Fatal(err)
		}
	}
	fw, err := mw.CreateFormFile("file", "big.torrent")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := fw.Write(content); err != nil {
		t.Fatal(err)
	}
	if err := mw.Close(); err != nil {
		t.Fatal(err)
	}
	req := httptest.NewRequest(http.MethodPost, "/api/stream/import", &buf)
	req.Header.Set("Content-Type", mw.FormDataContentType())
	w := httptest.NewRecorder()
	r.ServeHTTP(w, req)
	return w
}

// Favorites import of a .torrent above the old caps (8 MiB in the handler,
// ~1.5 MiB effective under the 2 MiB JSON body cap as base64) goes through as
// a multipart upload within the shared 64 MiB bound.
func TestStreamImport_MultipartLargeTorrent(t *testing.T) {
	gin.SetMode(gin.TestMode)
	r := gin.New()
	r.POST("/api/stream/import", StreamImport(hgAFavStreamer(t)))

	w := importMultipart(t, r, validTorrentOfSize(t, 17<<20), map[string]string{"name": "Big Pack"})
	if w.Code != http.StatusOK {
		t.Fatalf("status %d body %s, want 200", w.Code, w.Body.String())
	}
	var got struct{ InfoHash, Name string }
	if err := json.Unmarshal(w.Body.Bytes(), &got); err != nil || len(got.InfoHash) != 40 || got.Name != "Big Pack" {
		t.Fatalf("response %s (err %v)", w.Body.String(), err)
	}
}

func TestStreamImport_MultipartOversize413(t *testing.T) {
	gin.SetMode(gin.TestMode)
	r := gin.New()
	r.POST("/api/stream/import", StreamImport(hgAFavStreamer(t)))

	w := importMultipart(t, r, bytes.Repeat([]byte("x"), streamAddFileCap+1), nil)
	assertTooLarge413(t, w)
}

func TestStreamImport_MultipartBadFolderID(t *testing.T) {
	gin.SetMode(gin.TestMode)
	r := gin.New()
	r.POST("/api/stream/import", StreamImport(hgAFavStreamer(t)))

	w := importMultipart(t, r, validTorrentOfSize(t, 4096), map[string]string{"folderId": "abc"})
	if w.Code != http.StatusBadRequest || !strings.Contains(w.Body.String(), "invalid folderId") {
		t.Fatalf("status %d body %s, want 400 invalid folderId", w.Code, w.Body.String())
	}
}

func TestStreamImport_MultipartMissingFile(t *testing.T) {
	gin.SetMode(gin.TestMode)
	r := gin.New()
	r.POST("/api/stream/import", StreamImport(hgAFavStreamer(t)))

	var buf bytes.Buffer
	mw := multipart.NewWriter(&buf)
	_ = mw.WriteField("name", "x")
	_ = mw.Close()
	req := httptest.NewRequest(http.MethodPost, "/api/stream/import", &buf)
	req.Header.Set("Content-Type", mw.FormDataContentType())
	w := httptest.NewRecorder()
	r.ServeHTTP(w, req)
	if w.Code != http.StatusBadRequest {
		t.Fatalf("status %d body %s, want 400", w.Code, w.Body.String())
	}
}

// The route is exempt from the global BodyLimit, so a JSON body must keep
// that same 2 MiB cap from the handler itself — declared or chunked.
func TestStreamImport_JSONKeepsGlobalCap(t *testing.T) {
	gin.SetMode(gin.TestMode)
	r := gin.New()
	r.POST("/api/stream/import", StreamImport(hgAFavStreamer(t)))

	body := []byte(`{"magnet":"` + strings.Repeat("a", 3<<20) + `"}`)
	for _, declared := range []bool{true, false} {
		req := httptest.NewRequest(http.MethodPost, "/api/stream/import", bytes.NewReader(body))
		req.Header.Set("Content-Type", "application/json")
		if !declared {
			req.ContentLength = -1
		}
		w := httptest.NewRecorder()
		r.ServeHTTP(w, req)
		if w.Code != http.StatusRequestEntityTooLarge || !strings.Contains(w.Body.String(), "request body too large") {
			t.Fatalf("declared=%v: status %d body %.200s, want 413", declared, w.Code, w.Body.String())
		}
	}
}

// The web import sends the open folder as a multipart folderId: the favorite
// must land in it, as with the JSON body.
func TestStreamImport_MultipartFolderID(t *testing.T) {
	gin.SetMode(gin.TestMode)
	s := hgAFavStreamer(t)
	folder, err := s.Favorites().CreateFolder(context.Background(), 0, "Packs", nil, false)
	if err != nil {
		t.Fatal(err)
	}
	r := gin.New()
	r.POST("/api/stream/import", StreamImport(s))

	w := importMultipart(t, r, validTorrentOfSize(t, 4096), map[string]string{"folderId": strconv.Itoa(folder.ID), "name": "In Folder"})
	if w.Code != http.StatusOK {
		t.Fatalf("status %d body %s", w.Code, w.Body.String())
	}
	favs, err := s.Favorites().List(context.Background(), 0, true, true)
	if err != nil {
		t.Fatal(err)
	}
	for _, f := range favs {
		if f.Name == "In Folder" {
			if f.FolderID == nil || *f.FolderID != folder.ID {
				t.Fatalf("favorite folder = %v, want %d", f.FolderID, folder.ID)
			}
			return
		}
	}
	t.Fatalf("imported favorite not listed: %+v", favs)
}

// Media types are case-insensitive (RFC 9110): a "Multipart/Form-Data" upload
// is still a multipart import, not a malformed JSON body.
func TestStreamImport_MultipartMediaTypeCaseInsensitive(t *testing.T) {
	gin.SetMode(gin.TestMode)
	r := gin.New()
	r.POST("/api/stream/import", StreamImport(hgAFavStreamer(t)))

	var buf bytes.Buffer
	mw := multipart.NewWriter(&buf)
	fw, _ := mw.CreateFormFile("file", "a.torrent")
	_, _ = fw.Write(validTorrentOfSize(t, 4096))
	_ = mw.Close()
	req := httptest.NewRequest(http.MethodPost, "/api/stream/import", &buf)
	req.Header.Set("Content-Type", strings.Replace(mw.FormDataContentType(), "multipart/form-data", "Multipart/Form-Data", 1))
	w := httptest.NewRecorder()
	r.ServeHTTP(w, req)
	if w.Code != http.StatusOK {
		t.Fatalf("status %d body %s, want 200", w.Code, w.Body.String())
	}
}
