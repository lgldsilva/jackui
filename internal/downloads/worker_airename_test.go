package downloads

import (
	"context"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/anacrolix/torrent/metainfo"
	"github.com/lgldsilva/jackui/internal/ai"
	"github.com/lgldsilva/jackui/internal/config"
	"github.com/lgldsilva/jackui/internal/streamer"
	"github.com/lgldsilva/jackui/internal/transfer"
)

func TestMoveFileWithFallback(t *testing.T) {
	dir := t.TempDir()
	src := filepath.Join(dir, "a.txt")
	if err := os.WriteFile(src, []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	dst := filepath.Join(dir, "sub", "b.txt")
	if err := os.MkdirAll(filepath.Dir(dst), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := moveFileWithFallback(src, dst); err != nil {
		t.Fatalf("move: %v", err)
	}
	if fileExists(src) || !fileExists(dst) {
		t.Error("file should have moved src→dst")
	}
	if err := moveFileWithFallback(filepath.Join(dir, "missing"), dst); err == nil {
		t.Error("expected error moving a non-existent source")
	}
}

// aiRenameCompleted re-organizes a finished download Plex-style. With a non-nil
// AI client that has no providers, the rename chain falls back to the regex
// parser (no network) — enough to verify the file gets moved and the row's path
// is updated.
func TestAIRenameCompleted(t *testing.T) {
	// A provider that always 500s: the AI extraction fails and the rename chain
	// falls back to the regex parser — which still yields a Plex-style path, so
	// aiRenameCompleted moves the file regardless of the AI's outcome.
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		http.Error(w, "nope", http.StatusInternalServerError)
	}))
	defer srv.Close()
	aiClient := ai.New(config.AIConfig{
		Enabled:   true,
		Providers: map[string]config.AIProvider{"test": {BaseURL: srv.URL}},
		Chain:     []config.AIChainSlot{{Provider: "test", Model: "m"}},
	})
	if aiClient == nil {
		t.Fatal("ai.New should return a non-nil client with a resolvable provider")
	}
	store := newTestStore(t)
	downloadDir := t.TempDir()
	w := NewWorker(WorkerConfig{
		Store:       store,
		Streamer:    streamer.NewForTesting(),
		DataDir:     t.TempDir(),
		DownloadDir: downloadDir,
		AIClient:    aiClient,
	})
	d, err := store.Create(context.Background(), Download{UserID: 1, InfoHash: "h", FileIndex: 0, Magnet: "m", Name: "Inception"})
	if err != nil {
		t.Fatalf("Create: %v", err)
	}
	// Simulate the state right after moveCompletedFile: file in a per-torrent dir.
	cur := filepath.Join(downloadDir, "Inception", "Inception.2010.1080p.BluRay.x264.mkv")
	if err := os.MkdirAll(filepath.Dir(cur), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(cur, []byte("movie"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := store.SetFilePath(context.Background(), 1, d.ID, cur); err != nil {
		t.Fatal(err)
	}

	newDst := w.aiRenameCompleted(*d, cur)

	if newDst == "" {
		t.Fatal("aiRenameCompleted should return the new path when it moves the file")
	}
	if fileExists(cur) {
		t.Error("source should have been moved out of the per-torrent folder")
	}
	got, _ := store.Get(context.Background(), 1, d.ID)
	if got.FilePath == cur || got.FilePath == "" {
		t.Errorf("FilePath should point to the new organized path, got %q", got.FilePath)
	}
	if got.FilePath != newDst {
		t.Errorf("returned path %q should match the persisted FilePath %q", newDst, got.FilePath)
	}
	if !fileExists(got.FilePath) {
		t.Errorf("renamed file should exist at %q", got.FilePath)
	}
}

// aiRenameCompleted returns "" (a no-op signal) when the destination would equal
// the source — the caller relies on that to decide whether a stale torrent handle
// must be released.
func TestAIRenameCompleted_NoopReturnsEmpty(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		http.Error(w, "nope", http.StatusInternalServerError)
	}))
	defer srv.Close()
	aiClient := ai.New(config.AIConfig{
		Enabled:   true,
		Providers: map[string]config.AIProvider{"test": {BaseURL: srv.URL}},
		Chain:     []config.AIChainSlot{{Provider: "test", Model: "m"}},
	})
	store := newTestStore(t)
	downloadDir := t.TempDir()
	w := NewWorker(WorkerConfig{
		Store:       store,
		Streamer:    streamer.NewForTesting(),
		DataDir:     t.TempDir(),
		DownloadDir: downloadDir,
		AIClient:    aiClient,
	})
	d, err := store.Create(context.Background(), Download{UserID: 1, InfoHash: "h", FileIndex: 0, Magnet: "m", Name: "x"})
	if err != nil {
		t.Fatalf("Create: %v", err)
	}
	// A path that already sits where the rename chain would place it: missing on
	// disk, so GeneratePreview/Stat fail and the function must no-op with "".
	cur := filepath.Join(downloadDir, "missing", "missing.mkv")
	if got := w.aiRenameCompleted(*d, cur); got != "" {
		t.Errorf("expected empty path for a no-op rename, got %q", got)
	}
}

// runCompletionMove must AI-rename the file BEFORE reseeding (the leak fix): the
// rename moves the file and the reseed must reopen on the FINAL path. End-to-end,
// with a non-seed torrent, that also means the stale handle is dropped exactly
// once after the rename. Covers the rename-before-reseed ordering in
// runCompletionMove that no prior test exercised (whole-torrent rows skip rename).
func TestRunCompletionMove_RenamesBeforeReseed(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		http.Error(w, "nope", http.StatusInternalServerError)
	}))
	defer srv.Close()
	aiClient := ai.New(config.AIConfig{
		Enabled:   true,
		Providers: map[string]config.AIProvider{"test": {BaseURL: srv.URL}},
		Chain:     []config.AIChainSlot{{Provider: "test", Model: "m"}},
	})
	store := newTestStore(t)
	dataDir := t.TempDir()
	downloadDir := t.TempDir()
	tr := transfer.New()
	w := NewWorker(WorkerConfig{
		Store: store, Streamer: streamer.NewForTesting(),
		DataDir: dataDir, DownloadDir: downloadDir, Tracker: tr, AIClient: aiClient,
	})
	w.moveBackoff = time.Millisecond
	var drops []metainfo.Hash
	w.drop = func(h metainfo.Hash) { drops = append(drops, h) }

	const hashHex = "00112233445566778899aabbccddeeff00112233"
	const name = "Inception.2010.1080p.BluRay.x264.mkv"
	d, err := store.Create(context.Background(), Download{
		UserID: 1, InfoHash: hashHex, FileIndex: 0,
		Magnet: "magnet:?xt=urn:btih:" + hashHex, Name: name, FileSize: 5,
	})
	if err != nil {
		t.Fatalf("Create: %v", err)
	}
	// Stage the finished file in the cache as the worker's move source.
	if err := os.WriteFile(filepath.Join(dataDir, name), []byte("movie"), 0o644); err != nil {
		t.Fatal(err)
	}

	job := tr.Start(name, "download-move", 1, 5)
	startFixtureMove(t, w.store, d.ID)
	w.runCompletionMove(*d, name, []string{name}, false, 5, job)

	got, _ := store.Get(context.Background(), 1, d.ID)
	if got.Status != StatusCompleted {
		t.Fatalf("status = %q, want completed", got.Status)
	}
	// The row's path was moved into a Plex-style dir (rename ran), not left at the
	// raw per-torrent folder, and the file exists there.
	if !fileExists(got.FilePath) {
		t.Errorf("renamed file should exist at %q", got.FilePath)
	}
	if filepath.Base(filepath.Dir(got.FilePath)) == name {
		t.Errorf("file should have been renamed out of the raw %q folder, got %q", name, got.FilePath)
	}
	// Non-seed + renamed → reseedAfterCompletion drops the stale handle once.
	if len(drops) != 1 {
		t.Errorf("expected exactly 1 handle drop after rename, got %d", len(drops))
	}
}

// reseedAfterCompletion must ALWAYS drop a NON-seed download (download-to-bulk
// and renamed paths alike) so mmap/RSS on the finished file is released. Seed-
// tracker torrents reseed via Drop+EnsureActive instead (covered elsewhere).
func TestReseedAfterCompletion_NonSeedAlwaysDropsHandle(t *testing.T) {
	hashHex := "00112233445566778899aabbccddeeff00112233"
	cases := []struct {
		name    string
		renamed bool
	}{
		{"renamed (AI path) drops", true},
		{"not renamed (bulk finalize) drops", false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			w := NewWorker(WorkerConfig{
				Store:    newTestStore(t),
				Streamer: streamer.NewForTesting(), // no seed-trackers → MatchesSeedTrackerCached=false
				DataDir:  t.TempDir(),
			})
			var drops []metainfo.Hash
			w.drop = func(h metainfo.Hash) { drops = append(drops, h) }

			w.reseedAfterCompletion(Download{UserID: 1, ID: 7, InfoHash: hashHex, Name: "x"}, tc.renamed)

			if len(drops) != 1 {
				t.Fatalf("got %d drops, want 1", len(drops))
			}
		})
	}
}
