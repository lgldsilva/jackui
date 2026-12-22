package streamer

import (
	"os"
	"testing"

	"github.com/anacrolix/torrent/metainfo"
)

func TestMetainfoFiles(t *testing.T) {
	s := &Streamer{metainfoDir: t.TempDir()}
	mi := tinyMetainfo(t)
	h := mi.HashInfoBytes()
	if _, _, ok := s.MetainfoFiles(h); ok {
		t.Fatal("no cached metainfo must report !ok")
	}
	if err := s.SaveMetainfo(mi); err != nil {
		t.Fatal(err)
	}
	name, files, ok := s.MetainfoFiles(h)
	if !ok || name != "movie.mp4" || len(files) != 1 || files[0] != (MetainfoFile{Path: "movie.mp4", Length: 1024}) {
		t.Fatalf("MetainfoFiles = %q, %v, %v", name, files, ok)
	}

	// A cache entry of another torrent, or one that is not a torrent, says nothing.
	other := metainfo.Hash{1}
	if err := os.Rename(s.metainfoPath(h), s.metainfoPath(other)); err != nil {
		t.Fatal(err)
	}
	if _, _, ok := s.MetainfoFiles(other); ok {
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
