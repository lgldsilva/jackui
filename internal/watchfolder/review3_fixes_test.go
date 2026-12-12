package watchfolder

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"testing"
)

// A claimed file the process cannot read fails "unreadable" instead of
// staying in _processing forever.
func TestUnreadableFileFails(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("root reads any file")
	}
	e := newEnv(t)
	doc, _ := torrentDoc(t, "Pack", 2)
	e.drop("homelab/a.torrent", doc)
	if err := os.Chmod(filepath.Join(e.dir, "homelab", "a.torrent"), 0); err != nil {
		t.Fatal(err)
	}
	e.settle()
	if !e.exists("_failed/a.torrent") || !e.exists("_failed/a.torrent.error.txt") {
		t.Fatal("an unreadable file must go to _failed")
	}
}

// A symlink that stays inside the root is never read through either.
func TestReadItemRefusesInRootSymlink(t *testing.T) {
	dir := t.TempDir()
	doc, _ := torrentDoc(t, "Pack", 2)
	writeFile(t, filepath.Join(dir, "real.torrent"), doc)
	if err := os.Symlink("real.torrent", filepath.Join(dir, "link.torrent")); err != nil {
		t.Fatal(err)
	}
	root := openRoot(t, dir)
	_, err := readItem(context.Background(), root, "link.torrent", allowAll)
	var ie itemError
	if !errors.As(err, &ie) || ie.reason != ReasonInvalidTorrent {
		t.Fatalf("in-root symlink must be refused, got %v", err)
	}
}
