package handlers

import (
	"errors"
	"os"
	"path/filepath"
	"testing"

	"github.com/anacrolix/torrent/metainfo"
	"github.com/lgldsilva/jackui/internal/config"
	"github.com/lgldsilva/jackui/internal/downloads"
	"github.com/lgldsilva/jackui/internal/local"
)

type changingSizer func()

func (change changingSizer) CachedFileSize(metainfo.Hash, int) (int64, bool) {
	change()
	return 4, true
}

func TestManualLinkRejectsChangedFile(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "film")
	s := dedupStore(t)
	lk := dedupLinker{dls: s, userID: 1, username: "alice", hash: metainfo.NewHashFromHex(linkHashHex),
		b: local.NewBrowser([]config.ExternalMount{{Name: "Lib", Path: dir}})}
	for _, change := range []string{"deleted", "replaced", "truncated"} {
		writeFile(t, path, []byte("film"))
		lk.sz = changingSizer(func() {
			if change == "truncated" {
				writeFile(t, path, []byte("x"))
				return
			}
			if err := os.Rename(path, path+"."+change); err != nil {
				t.Fatal(err)
			}
			if change == "replaced" {
				writeFile(t, path, []byte("mine"))
			}
		})
		if err := lk.link(t.Context(), dedupLinkItem{Mount: "Lib", RelPath: "film"}); !errors.Is(err, downloads.ErrLinkGone) {
			t.Errorf("%s: %v", change, err)
		}
	}
	if rows, err := s.ListAllStrict(t.Context()); err != nil || len(rows) != 0 {
		t.Fatalf("rows %v, %v", rows, err)
	}
}
