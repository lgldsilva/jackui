package downloads

import (
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/anacrolix/torrent/metainfo"

	"github.com/lgldsilva/jackui/internal/ai"
	"github.com/lgldsilva/jackui/internal/config"
	"github.com/lgldsilva/jackui/internal/streamer"
	"github.com/lgldsilva/jackui/internal/transfer"
)

// The rename moves the file under downloadDir/<user>: a download whose place
// somebody else chose (an *arr import, a picked destination) stays there.
func TestAIRenameLeavesChosenPlacesAlone(t *testing.T) {
	cases := []struct {
		name string
		d    Download
		want bool
	}{
		{"web download", Download{}, true},
		{"sonarr", Download{Source: SourceArr}, false},
		{"picked destination", Download{DestBase: "/srv/films"}, false},
	}
	for _, c := range cases {
		if got := renamable(c.d); got != c.want {
			t.Errorf("%s: renamable = %t, want %t", c.name, got, c.want)
		}
	}
}

// Through the completion move, with an AI chain configured: only a video the
// user did not place is renamed (the chain fails here, so the regex names it).
func TestCompletionMoveRenamesOnlyUnplacedVideo(t *testing.T) {
	cases := []struct {
		name, file string
		change     func(*Download, string)
		renamed    bool
	}{
		{"web video", "Inception.2010.1080p.BluRay.x264.mkv", func(*Download, string) {}, true},
		{"sonarr", "Inception.2010.1080p.BluRay.x264.mkv", func(d *Download, _ string) { d.Source = SourceArr }, false},
		{"picked destination", "Inception.2010.1080p.BluRay.x264.mkv", func(d *Download, dir string) { d.DestBase = dir }, false},
		{"disc image", "ubuntu-24.04-desktop-amd64.iso", func(*Download, string) {}, false},
		{"single track", "Artist - Song (2010).flac", func(*Download, string) {}, false},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			w, store, dataDir := renamingWorker(t)
			row := Download{UserID: 1, InfoHash: "00112233445566778899aabbccddeeff00112233", Name: c.file, FileSize: 5}
			c.change(&row, t.TempDir())
			row.Magnet = "magnet:?xt=urn:btih:" + row.InfoHash
			d, err := store.Create(t.Context(), row)
			if err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(filepath.Join(dataDir, c.file), []byte("movie"), 0o600); err != nil {
				t.Fatal(err)
			}
			startFixtureMove(t, w.store, d.ID)
			w.runCompletionMove(*d, c.file, []string{c.file}, false, 5, w.tracker.Start(c.file, "download-move", 1, 5))
			got, err := store.Get(t.Context(), 1, d.ID)
			if err != nil {
				t.Fatal(err)
			}
			if renamed := strings.Contains(got.FilePath, "Filmes"); renamed != c.renamed || !fileExists(got.FilePath) {
				t.Errorf("file at %q, renamed = %t, want %t", got.FilePath, renamed, c.renamed)
			}
		})
	}
}

// A username that cannot be resolved right now must not put the renamed file
// in the bare download root.
func TestAIRenameUsesTheFallbackUserFolder(t *testing.T) {
	w, _, _ := renamingWorker(t)
	w.resolveUsername = func(int) string { return "" }
	w.fallbackUser = "root"
	current := filepath.Join(w.downloadDir, "Inception.2010.1080p.BluRay.x264.mkv")
	if err := os.WriteFile(current, []byte("movie"), 0o600); err != nil {
		t.Fatal(err)
	}
	got := w.aiRenameCompleted(Download{ID: 1, UserID: 1}, current)
	if !strings.HasPrefix(got, filepath.Join(w.downloadDir, "root")+string(os.PathSeparator)) {
		t.Errorf("renamed to %q, want it under the fallback user's folder", got)
	}
}

func renamingWorker(t *testing.T) (*Worker, *Store, string) {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		http.Error(w, "nope", http.StatusInternalServerError)
	}))
	t.Cleanup(srv.Close)
	client := ai.New(config.AIConfig{
		Enabled:   true,
		Providers: map[string]config.AIProvider{"test": {BaseURL: srv.URL}},
		Chain:     []config.AIChainSlot{{Provider: "test", Model: "m"}},
	})
	store, dataDir := newTestStore(t), t.TempDir()
	w := NewWorker(WorkerConfig{
		Store: store, Streamer: streamer.NewForTesting(), DataDir: dataDir,
		DownloadDir: t.TempDir(), Tracker: transfer.New(), AIClient: client,
	})
	w.moveBackoff = time.Millisecond
	w.drop = func(metainfo.Hash) {}
	return w, store, dataDir
}
