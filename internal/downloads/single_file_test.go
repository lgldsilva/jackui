package downloads

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/lgldsilva/jackui/internal/streamer"
)

const inception = "Inception.2010.1080p.BluRay.x264.mkv"

// initWhole runs the init of a whole-torrent row of the given origin over a
// torrent with those files; prepare acts on the store before it.
func initWhole(t *testing.T, source string, files [][]string, prepare func(*Store, Download)) (*Worker, *trackedDL, *Download, string) {
	t.Helper()
	w, store, dataDir := renamingWorker(t)
	s, err := streamer.New(streamer.Config{DataDir: t.TempDir(), ListenPort: 0})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(s.Close)
	w.streamer = s
	mi := wholeSpecTorrent(t, "Pack", files).Metainfo()
	st, err := s.Client().AddTorrent(&mi)
	if err != nil {
		t.Fatal(err)
	}
	<-st.GotInfo()
	row := Download{UserID: 1, InfoHash: st.InfoHash().HexString(), FileIndex: FileIndexWholeTorrent, Name: "Pack",
		Magnet: "magnet:?xt=urn:btih:" + st.InfoHash().HexString(), Source: source}
	d, err := store.Create(t.Context(), row)
	if err != nil {
		t.Fatal(err)
	}
	if prepare != nil {
		prepare(store, row)
	}
	w.mu.Lock()
	w.pending[d.ID] = func() {}
	w.mu.Unlock()
	td, _, ok := w.resolveAndTrackDownload(context.Background(), *d)
	if !ok {
		t.Fatal("the download did not start")
	}
	got, err := store.Get(t.Context(), 1, d.ID)
	if err != nil {
		t.Fatal(err)
	}
	return w, td, got, dataDir
}

func TestOnlyASingleFileWatchlistHitBecomesAFileRow(t *testing.T) {
	one, two := [][]string{{inception}}, [][]string{{inception}, {"Inception.srt"}}
	for name, tc := range map[string]struct {
		source string
		files  [][]string
		want   int
	}{
		"watchlist, one file":       {SourceWatchlist, one, 0},
		"watchlist, several files":  {SourceWatchlist, two, FileIndexWholeTorrent},
		"arr, one file":             {SourceArr, one, FileIndexWholeTorrent},
		"web or watch folder, one ": {"", one, FileIndexWholeTorrent},
	} {
		t.Run(name, func(t *testing.T) {
			_, td, row, _ := initWhole(t, tc.source, tc.files, nil)
			if row.FileIndex != tc.want || (td.whole != nil) != (tc.want == FileIndexWholeTorrent) {
				t.Errorf("file index %d (tracked whole: %t), want %d", row.FileIndex, td.whole != nil, tc.want)
			}
		})
	}
}

// The owner added the file by hand meanwhile: that row has the index.
func TestSingleFileHitStaysWholeWhenTheFileHasARow(t *testing.T) {
	_, td, row, _ := initWhole(t, SourceWatchlist, [][]string{{inception}}, func(s *Store, d Download) {
		d.FileIndex, d.Source = 0, ""
		mustAdd(t, s, d)
	})
	if row.FileIndex != FileIndexWholeTorrent || td.whole == nil {
		t.Errorf("file index %d, want the row left whole", row.FileIndex)
	}
}

// What a file row gets and a whole one does not: the rename, and being found
// by a later torrent that holds the same file.
func TestSingleFileWatchlistHitIsRenamedAndLinkable(t *testing.T) {
	w, td, row, dataDir := initWhole(t, SourceWatchlist, [][]string{{inception}}, nil)
	if err := os.MkdirAll(filepath.Join(dataDir, "Pack"), 0o700); err != nil {
		t.Fatal(err)
	}
	rel := filepath.Join("Pack", inception)
	if err := os.WriteFile(filepath.Join(dataDir, rel), []byte("film"), 0o600); err != nil {
		t.Fatal(err)
	}
	startFixtureMove(t, w.store, row.ID)
	w.runCompletionMove(*row, "Pack", []string{rel}, td.whole != nil, 4, w.tracker.Start("Pack", "download-move", 1, 4))
	got, err := w.store.Get(t.Context(), 1, row.ID)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(got.FilePath, "Filmes") || !fileExists(got.FilePath) {
		t.Errorf("file at %q, want it renamed", got.FilePath)
	}
	if found, err := w.store.CompletedBySize(t.Context(), 1, got.FileSize); err != nil || len(found) != 1 {
		t.Errorf("found by size: %+v, %v", found, err)
	}
}
