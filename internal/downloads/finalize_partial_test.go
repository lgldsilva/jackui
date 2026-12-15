package downloads

import (
	"context"
	"os"
	"path/filepath"
	"testing"
)

// A whole torrent is in place only when EVERY file is: a move cut by a restart
// or leftover .part files must go on to the move, not be declared done.
func TestFinalizeBulkWholeTorrentNeedsEveryFile(t *testing.T) {
	files := []string{"Pack/S01/E01.mkv", "Pack/S01/E02.mkv", "Pack/.pad/17"}
	cases := []struct {
		name    string
		present []string
		ok      bool
	}{
		{"all of them", []string{"S01/E01.mkv", "S01/E02.mkv"}, true},
		{"a move cut halfway", []string{"S01/E01.mkv"}, false},
		{"leftovers of a download", []string{"S01/E01.mkv", "S01/E02.mkv.part"}, false},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			dl := t.TempDir()
			w, store := newBulkWorker(t, dl, "", false)
			d, err := store.Create(context.Background(), Download{UserID: 1, InfoHash: "h", FileIndex: FileIndexWholeTorrent, Magnet: "m", Name: "Pack"})
			if err != nil {
				t.Fatal(err)
			}
			destDir := filepath.Join(dl, "alice", "Pack")
			if err := os.MkdirAll(filepath.Join(destDir, "S01"), 0o755); err != nil {
				t.Fatal(err)
			}
			for _, f := range c.present {
				if err := os.WriteFile(filepath.Join(destDir, f), []byte("x"), 0o600); err != nil {
					t.Fatal(err)
				}
			}
			if _, ok, _ := w.tryFinalizeBulk(*d, "Pack", files, true); ok != c.ok {
				t.Fatalf("ok = %t, want %t", ok, c.ok)
			}
		})
	}
}
