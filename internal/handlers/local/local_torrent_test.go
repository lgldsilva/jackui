package local

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/lgldsilva/jackui/internal/downloadpurge"
	"github.com/lgldsilva/jackui/internal/downloads"
	"github.com/lgldsilva/jackui/internal/streamer"
)

// Regression: the same release of two trackers has one name in the cache. Deleting a
// copy of the finished one wiped what the other, paused, had downloaded.
func TestForgetTorrent_LeavesTheCacheOfAnotherOne(t *testing.T) {
	data := t.TempDir()
	s, err := streamer.New(streamer.Config{DataDir: data, ListenPort: freePort(t)})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(s.Close)
	part := filepath.Join(data, favName, "film.mkv.part")
	if err := os.MkdirAll(filepath.Dir(part), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(part, []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	linkedPurge{s: s, by: alice}.forgetTorrent(downloadpurge.CopyRemoval{
		Row: &downloads.Download{Name: favName, InfoHash: hashA}, Last: true,
	})
	if _, err := os.Stat(part); err != nil {
		t.Error(err)
	}
}
