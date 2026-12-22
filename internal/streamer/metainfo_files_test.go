package streamer

import (
	"os"
	"testing"
	"time"

	"github.com/anacrolix/torrent"
	"github.com/anacrolix/torrent/metainfo"
)

func TestMetainfoLayout(t *testing.T) {
	s := &Streamer{metainfoDir: t.TempDir()}
	mi := tinyMetainfo(t)
	h := mi.HashInfoBytes()
	if _, ok := s.MetainfoLayout(h); ok {
		t.Fatal("no cached metainfo must report !ok")
	}
	if err := s.SaveMetainfo(mi); err != nil {
		t.Fatal(err)
	}
	got, ok := s.MetainfoLayout(h)
	if !ok || got.Name != "movie.mp4" || got.Length != 1024 || len(got.Files) != 1 || got.Files[0] != (MetainfoFile{Path: "movie.mp4", Length: 1024}) {
		t.Fatalf("MetainfoLayout = %+v, %v", got, ok)
	}

	// A cache entry of another torrent, or one that is not a torrent, says nothing.
	other := metainfo.Hash{1}
	if err := os.Rename(s.metainfoPath(h), s.metainfoPath(other)); err != nil {
		t.Fatal(err)
	}
	if _, ok := s.MetainfoLayout(other); ok {
		t.Fatal("metainfo of another hash accepted")
	}
}

func TestActiveUses(t *testing.T) {
	s := NewForTesting()
	s.cfg.DataDir = "/cache"
	tor := newTestTorrent(t)
	name := tor.Name()
	if s.ActiveUses("/cache/" + name) {
		t.Fatal("no torrent is active")
	}
	s.active[tor.InfoHash()] = &entry{t: tor}
	s.markRelocated(tor.InfoHash(), tor, map[int]string{0: "/bulk/a"})
	for path, want := range map[string]bool{
		"/bulk/a": true, "/bulk/b": false, "/cache/" + name: true, "/cache/" + name + "/x": true,
		"/cache/" + name + ".part": true, "/cache/other": false, "/elsewhere/" + name: false,
	} {
		if got := s.ActiveUses(path); got != want {
			t.Errorf("ActiveUses(%q) = %v, want %v", path, got, want)
		}
	}
}

func TestHoldAdds(t *testing.T) {
	s, err := NewOfflineForTesting(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { s.Close() })
	release, opened := s.HoldAdds(), make(chan error, 1)
	var hash metainfo.Hash
	hash[0] = 1
	go func() {
		_, _, err := s.addSpec(&torrent.TorrentSpec{AddTorrentOpts: torrent.AddTorrentOpts{InfoHash: hash}})
		opened <- err
	}()
	select {
	case <-opened:
		t.Error("a torrent was opened")
	case <-time.After(50 * time.Millisecond):
	}
	if active, _ := s.LiveFiles(hash); active {
		t.Error("active while adds are held")
	}
	release()
	if err := <-opened; err != nil {
		t.Fatal(err)
	}
	if active, _ := s.LiveFiles(hash); !active {
		t.Error("in the client, and not seen")
	}
}
