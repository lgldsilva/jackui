package handlers

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/gin-gonic/gin"

	"github.com/lgldsilva/jackui/internal/downloads"
	"github.com/lgldsilva/jackui/internal/streamer"
)

// promoteHiddenFixture serves the promote routes to an account with one hidden
// and one visible finished download, counting the calls to the AI provider.
type promoteHiddenFixture struct {
	router          *gin.Engine
	hidden, visible *downloads.Download
	aiCalls         *atomic.Int32
}

func newPromoteHiddenFixture(t *testing.T) promoteHiddenFixture {
	t.Helper()
	gin.SetMode(gin.TestMode)
	calls := &atomic.Int32{}
	provider := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		calls.Add(1)
		_, _ = w.Write([]byte(`{"choices":[{"message":{"content":"{\"title\":\"Clean\",\"kind\":\"movie\"}"}}]}`))
	}))
	t.Cleanup(provider.Close)
	store := hgAStore(t)
	secretDir, openDir := t.TempDir(), t.TempDir()
	f := promoteHiddenFixture{router: gin.New(), aiCalls: calls,
		hidden: finishedDownload(t, store, mgrHashA, filepath.Join(secretDir, "Secret.2020.mkv")), visible: finishedDownload(t, store, mgrHashB, filepath.Join(openDir, "Open.2021.mkv"))}
	deps := PromoteDeps{Store: store, Streamer: streamer.NewForTesting(), SharedDir: t.TempDir(), Tracker: hgADrainedTracker(t),
		AIClient: aiClientFor(t, provider.URL),
		// Closed unless the request reveals it, like buildHiddenDownloadFilter.
		Hidden: func(c *gin.Context, _ int) (hiddenDownloadFilter, error) {
			if c.GetHeader("X-JackUI-Reveal-Hidden") == "1" {
				return hiddenDownloadFilter{}, nil
			}
			return hiddenDownloadFilter{prefixes: []string{secretDir}}, nil
		}}
	f.router.POST("/preview", DownloadsPromotePreview(deps))
	f.router.POST("/promote", DownloadsPromoteBatch(deps))
	f.router.POST("/promote/:id", DownloadsPromote(deps))
	return f
}

// finishedDownload is a completed download of its own torrent, file on disk.
func finishedDownload(t *testing.T, store *downloads.Store, hash, path string) *downloads.Download {
	t.Helper()
	ctx := context.Background()
	if err := os.WriteFile(path, []byte("payload"), 0o644); err != nil {
		t.Fatal(err)
	}
	d, err := store.Create(ctx, downloads.Download{InfoHash: hash, Name: filepath.Base(path), Magnet: MagnetPrefix + hash, FilePath: path, FileSize: 7})
	if err != nil {
		t.Fatal(err)
	}
	if err := errors.Join(store.SetFilePath(ctx, 0, d.ID, path), store.SetStatus(ctx, 0, d.ID, downloads.StatusCompleted)); err != nil {
		t.Fatal(err)
	}
	if d, err = store.Get(ctx, 0, d.ID); err != nil {
		t.Fatal(err)
	}
	return d
}

func (f promoteHiddenFixture) post(path, body string, reveal bool) *httptest.ResponseRecorder {
	req := httptest.NewRequest(http.MethodPost, path, strings.NewReader(body))
	if reveal {
		req.Header.Set("X-JackUI-Reveal-Hidden", "1")
	}
	w := httptest.NewRecorder()
	f.router.ServeHTTP(w, req)
	return w
}

func (f promoteHiddenFixture) ids(d ...*downloads.Download) string {
	list := []int{}
	for _, one := range d {
		list = append(list, one.ID)
	}
	raw, _ := json.Marshal(promoteReq{IDs: list, RenameIA: true, KeepSeeding: true})
	return string(raw)
}

// The previews used to send the name of a hidden download to the AI provider,
// and to answer with it, for whoever knew the id.
func TestPromotePreview_HiddenDownloadIsNotFound(t *testing.T) {
	f := newPromoteHiddenFixture(t)

	w := f.post("/preview", f.ids(f.hidden), false)
	if body := w.Body.String(); strings.Contains(body, "Secret") || !strings.Contains(body, errDownloadNotFound) {
		t.Errorf("body = %s, want only %q", body, errDownloadNotFound)
	}
	if n := f.aiCalls.Load(); n != 0 {
		t.Errorf("AI calls = %d for a hidden download, want 0", n)
	}

	// Controls: the provider is reached for a visible one, and once revealed.
	if w := f.post("/preview", f.ids(f.visible), false); !strings.Contains(w.Body.String(), "Open.2021.mkv") || f.aiCalls.Load() == 0 {
		t.Errorf("visible: body = %s, AI calls = %d", w.Body.String(), f.aiCalls.Load())
	}
	if w := f.post("/preview", f.ids(f.hidden), true); !strings.Contains(w.Body.String(), "Secret.2020.mkv") {
		t.Errorf("revealed: body = %s", w.Body.String())
	}
}

// Promoting asks the AI too (renameIA), and would move the file.
func TestPromote_HiddenDownloadIsNotFound(t *testing.T) {
	f := newPromoteHiddenFixture(t)

	one := f.post("/promote/"+strconv.Itoa(f.hidden.ID), `{"renameIA":true}`, false)
	if one.Code != http.StatusNotFound || strings.Contains(one.Body.String(), "Secret") {
		t.Errorf("one: status = %d, body = %s; want 404", one.Code, one.Body.String())
	}
	batch := f.post("/promote", f.ids(f.hidden), false)
	if body := batch.Body.String(); strings.Contains(body, "Secret") || !strings.Contains(body, errDownloadNotFound) {
		t.Errorf("batch: body = %s, want only %q", body, errDownloadNotFound)
	}
	if n := f.aiCalls.Load(); n != 0 {
		t.Errorf("AI calls = %d for a hidden download, want 0", n)
	}
	if _, err := os.Stat(f.hidden.FilePath); err != nil {
		t.Errorf("the hidden file must stay where it is: %v", err)
	}

	// A hidden one does not stop the visible ones after it.
	var mixed struct {
		Promoted []downloads.Download `json:"promoted"`
		Failed   []struct{ ID int }   `json:"failed"`
	}
	w := f.post("/promote", f.ids(f.hidden, f.visible), false)
	if err := json.Unmarshal(w.Body.Bytes(), &mixed); err != nil {
		t.Fatal(err)
	}
	if len(mixed.Promoted) != 1 || mixed.Promoted[0].ID != f.visible.ID || len(mixed.Failed) != 1 || mixed.Failed[0].ID != f.hidden.ID {
		t.Errorf("mixed: body = %s", w.Body.String())
	}
	if n := f.aiCalls.Load(); n != 1 {
		t.Errorf("AI calls = %d, want 1 for the visible download", n)
	}
}

// The curtain the server wires hides by favourite too, per account.
func TestPromoteDeps_HiddenUsesTheDownloadsCurtain(t *testing.T) {
	deps := PromoteDeps{Hidden: ManagerHiddenCurtain(newAdapterCurtainFixture(t), nil, nil)}
	hides := func(d PromoteDeps, reveal bool) bool {
		filter, ok := d.hidden(adapterCurtainRequest(t, reveal), 4)
		return ok && filter.hides(downloads.Download{Name: "Secret Movie"})
	}
	if !hides(deps, false) {
		t.Error("the owner's hidden favourite must hide the download")
	}
	if hides(deps, true) || hides(PromoteDeps{}, false) {
		t.Error("revealed or not wired: nothing is hidden")
	}
}

// A visible torrent folder with a hidden one inside: moving it whole would take
// that one along to the shared library.
func TestPromote_FolderHoldingAHiddenOneStays(t *testing.T) {
	gin.SetMode(gin.TestMode)
	store, shared := hgAStore(t), t.TempDir()
	pack := filepath.Join(t.TempDir(), "Pack")
	extras := filepath.Join(pack, "Extras")
	if err := os.MkdirAll(extras, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(extras, "secret.mkv"), []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	ctx := t.Context()
	d, err := store.Create(ctx, downloads.Download{InfoHash: mgrHashA, Name: "Pack", Magnet: MagnetPrefix + mgrHashA, FileIndex: downloads.FileIndexWholeTorrent})
	if err != nil {
		t.Fatal(err)
	}
	if err := errors.Join(store.SetFilePath(ctx, 0, d.ID, pack), store.SetStatus(ctx, 0, d.ID, downloads.StatusCompleted)); err != nil {
		t.Fatal(err)
	}
	deps := PromoteDeps{Store: store, Streamer: streamer.NewForTesting(), SharedDir: shared, Tracker: hgADrainedTracker(t),
		Hidden: func(c *gin.Context, _ int) (hiddenDownloadFilter, error) {
			if c.GetHeader("X-JackUI-Reveal-Hidden") == "1" {
				return hiddenDownloadFilter{}, nil
			}
			return hiddenDownloadFilter{prefixes: []string{extras}}, nil
		}}
	f := promoteHiddenFixture{router: gin.New()}
	f.router.POST("/preview", DownloadsPromotePreview(deps))
	f.router.POST("/promote", DownloadsPromoteBatch(deps))
	f.router.POST("/promote/:id", DownloadsPromote(deps))

	for path, body := range map[string]string{"/preview": f.ids(d), "/promote": f.ids(d), "/promote/" + strconv.Itoa(d.ID): `{}`} {
		if got := f.post(path, body, false).Body.String(); !strings.Contains(got, errPromoteNotWhole.Error()) || strings.Contains(got, "Extras") {
			t.Errorf("%s = %s, want only %q", path, got, errPromoteNotWhole)
		}
	}
	if _, err := os.Stat(filepath.Join(extras, "secret.mkv")); err != nil {
		t.Errorf("the hidden file must stay where it is: %v", err)
	}
	if got := f.post("/preview", f.ids(d), true).Body.String(); strings.Contains(got, errPromoteNotWhole.Error()) {
		t.Errorf("revealed: %s", got)
	}
}
