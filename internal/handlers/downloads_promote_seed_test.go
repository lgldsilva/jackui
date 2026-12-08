package handlers

import (
	"context"
	"encoding/json"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/gin-gonic/gin"

	"github.com/lgldsilva/jackui/internal/downloads"
	"github.com/lgldsilva/jackui/internal/streamer"
)

// keptSeedRow is a keep_seeding row whose file lives on a (fake) Drive mount.
func keptSeedRow(t *testing.T) (*downloads.Store, *downloads.Download, string) {
	t.Helper()
	store, err := downloads.New(seededPool(t, 0, 1))
	if err != nil {
		t.Fatal(err)
	}
	mount := t.TempDir()
	file := filepath.Join(mount, "movie.mkv")
	if err := os.WriteFile(file, []byte("12345"), 0o644); err != nil {
		t.Fatal(err)
	}
	hash := strings.Repeat("ab", 20)
	d, err := store.CreateSeedingFromFile(context.Background(), downloads.Download{UserID: 0, InfoHash: hash, FileIndex: 0,
		FilePath: file, FileSize: 5, Name: "movie.mkv", Magnet: "magnet:?xt=urn:btih:" + hash})
	if err != nil {
		t.Fatal(err)
	}
	return store, d, file
}

// Promoting a row that seeds a Drive publication would MOVE the file off the
// rclone mount (deleting the Drive copy): refused with 409, file untouched.
func TestDownloadsPromote_RefusesAKeptDriveSeed(t *testing.T) {
	gin.SetMode(gin.TestMode)
	store, d, file := keptSeedRow(t)
	deps := PromoteDeps{Store: store, Streamer: streamer.NewForTesting(), SharedDir: t.TempDir()}
	router := gin.New()
	router.POST("/api/downloads/:id/promote", DownloadsPromote(deps))
	router.POST("/api/downloads/promote", DownloadsPromoteBatch(deps))

	w := hgADo(router, "POST", "/api/downloads/"+itoa(d.ID)+"/promote", []byte("{}"))
	if w.Code != http.StatusConflict || !strings.Contains(w.Body.String(), errPromoteDriveSeed.Error()) {
		t.Fatalf("single: status=%d body=%s, want 409", w.Code, w.Body.String())
	}
	w = hgADo(router, "POST", "/api/downloads/promote", []byte(`{"ids":[`+itoa(d.ID)+`]}`))
	var resp struct {
		Promoted []downloads.Download `json:"promoted"`
		Failed   []map[string]any     `json:"failed"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &resp); err != nil || len(resp.Promoted) != 0 || len(resp.Failed) != 1 ||
		resp.Failed[0]["error"] != errPromoteDriveSeed.Error() {
		t.Fatalf("batch: %d %s", w.Code, w.Body.String())
	}
	if _, err := os.Stat(file); err != nil {
		t.Fatalf("the Drive copy moved: %v", err)
	}
	if b, _ := json.Marshal(d); !strings.Contains(string(b), `"keepSeeding":true`) {
		t.Fatalf("keepSeeding not serialized: %s", b)
	}
}
