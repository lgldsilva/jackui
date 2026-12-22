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
