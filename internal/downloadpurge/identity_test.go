package downloadpurge

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/lgldsilva/jackui/internal/streamer"
)

func TestPaddingNeverACandidate(t *testing.T) {
	dir := t.TempDir()
	m := &torrentMeta{name: "Pack", hash: "test", files: []streamer.MetainfoFile{
		{Path: "Pack/a.nfo", Length: 3},
		{Path: "Pack/.pad/4", Offset: 3, Length: 4, Pad: true},
	}, layout: streamer.MetainfoLayout{Length: 7, PieceLength: 7, Pieces: sha1Of("nfo\x00\x00\x00\x00")}}
	if err := os.Mkdir(filepath.Join(dir, ".pad"), 0o700); err != nil {
		t.Fatal(err)
	}
	for rel, data := range map[string]string{"a.nfo": "nfo", ".pad/4": "mine"} {
		if err := os.WriteFile(filepath.Join(dir, rel), []byte(data), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	for _, index := range []int{whole, 1} {
		for _, f := range append(m.filesIn(folder{dir, true}, index), m.cachedFiles(dir, index)...) {
			if f.index == 1 {
				t.Errorf("listed padding %q", f.path)
			}
		}
	}
	refs := (&Purger{downloadDir: dir}).newDataRefs(nil)
	refs.metas[m.hash] = m
	for i, rel := range []string{"a.nfo", ".pad/4"} {
		f := dataFile{hash: m.hash, index: i, path: filepath.Join(dir, rel), home: dir, size: m.files[i].Length}
		if _, err := refs.verify(f, newDataRoot(dir), rel); (err == nil) == m.files[i].Pad {
			t.Errorf("proof of %q: %v", rel, err)
		}
	}
}
