package downloadpurge

import (
	"errors"
	"os"
	"path/filepath"
	"testing"
)

// A symlink swapped in after the check must not lead to a file beside it, though
// os.Root follows links inside the root.
func TestUnlink_FolderSwappedForASymlink(t *testing.T) {
	f := newFixture(t)
	mine, victim := f.file("alice/Film/film.mkv"), f.file("bob/film.mkv")
	checked, err := os.Lstat(mine)
	f.must(err)
	f.must(os.Rename(filepath.Dir(mine), filepath.Join(f.dl, "aside")))
	f.must(os.Symlink("../bob", filepath.Dir(mine)))
	root, err := os.OpenRoot(f.dl)
	f.must(err)
	defer func() { _ = root.Close() }()
	if err := unlink(root, "alice/Film/film.mkv", checked); !errors.Is(err, errReplaced) {
		t.Errorf("unlink = %v, want %v", err, errReplaced)
	}
	f.want(true, victim)
	if err := unlink(root, "alice/Film/gone.mkv", checked); !os.IsNotExist(err) {
		t.Errorf("unlink of a missing file = %v", err)
	}
	if err := unlink(root, "nowhere/film.mkv", checked); !os.IsNotExist(err) {
		t.Errorf("unlink in a missing folder = %v", err)
	}
}
