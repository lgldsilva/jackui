package handlers

import (
	"net/http"
	"testing"

	"github.com/gin-gonic/gin"
)

// Only the server knows where a file is: a path sent with the request is kept
// relative, or the curtain would take it, and the label next to it, for the
// torrent's resolved ones.
func TestDownloadsCreate_KeepsTheSentPathRelative(t *testing.T) {
	gin.SetMode(gin.TestMode)
	store := hgAStore(t)
	r := gin.New()
	r.POST("/one", DownloadsCreate(store, nil))
	r.POST("/batch", DownloadsBatchCreate(store, nil))
	const torrent = `{"infoHash":"` + mgrHashA + `","magnet":"magnet:?xt=urn:btih:` + mgrHashA + `","name":"Label","paused":true,`
	for _, q := range []struct{ path, body string }{
		{"/one", torrent + `"fileIndex":1,"filePath":"/data/Pack/one.mkv"}`},
		{"/batch", torrent + `"files":[{"fileIndex":2,"filePath":"//data/Pack/two.mkv"},{"fileIndex":3,"filePath":"Pack/three.mkv"}]}`},
	} {
		if code, body := call(t, r, http.MethodPost, q.path, q.body); code != http.StatusOK {
			t.Fatalf("%s = %d %s", q.path, code, body)
		}
	}
	rows, err := store.List(t.Context(), 0)
	if err != nil || len(rows) != 3 {
		t.Fatalf("%d rows, %v", len(rows), err)
	}
	want := map[int]string{1: "data/Pack/one.mkv", 2: "data/Pack/two.mkv", 3: "Pack/three.mkv"}
	for _, d := range rows {
		if d.FilePath != want[d.FileIndex] {
			t.Errorf("file %d kept %q, want %q", d.FileIndex, d.FilePath, want[d.FileIndex])
		}
	}
}
