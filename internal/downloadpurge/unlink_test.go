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
	if err := New(f.cfg).unlink(t.Context(), root, "alice/Film/film.mkv", checked); !errors.Is(err, errReplaced) {
		t.Errorf("unlink = %v, want %v", err, errReplaced)
	}
	f.want(true, victim)
	if err := New(f.cfg).unlink(t.Context(), root, "alice/Film/gone.mkv", checked); !os.IsNotExist(err) {
		t.Errorf("unlink of a missing file = %v", err)
	}
	if err := New(f.cfg).unlink(t.Context(), root, "nowhere/film.mkv", checked); !os.IsNotExist(err) {
		t.Errorf("unlink in a missing folder = %v", err)
	}
}

// Whatever is done to the file, or to its name, halfway through: only the file that
// was examined goes, and nothing is overwritten.
func TestUnlink_ChangedHalfway(t *testing.T) {
	for name, tc := range map[string]struct {
		do   func(f *fixture, p, private string)
		err  bool
		want map[string]string // what is left, by name; a "*" ends one that is made up
	}{
		"nothing happens":        {func(*fixture, string, string) {}, false, map[string]string{}},
		"a new file at the name": {func(f *fixture, p, _ string) { f.must(os.WriteFile(p, []byte("new"), 0o600)) }, false, map[string]string{"a.mkv": "new"}},
		"it is written to":       {func(f *fixture, _, private string) { f.must(os.WriteFile(private, []byte("written to"), 0o600)) }, true, map[string]string{"a.mkv": "written to"}},
		"both": {func(f *fixture, p, private string) {
			f.must(os.WriteFile(p, []byte("new"), 0o600))
			f.must(os.WriteFile(private, []byte("old"), 0o600))
		}, true, map[string]string{"a.mkv": "new", "a.mkv.kept-*": "old"}},
		"somebody else deletes it": {func(f *fixture, _, private string) { f.must(os.Remove(private)) }, true, map[string]string{}},
	} {
		t.Run(name, func(t *testing.T) {
			f := newFixture(t)
			p := f.file("x/a.mkv")
			checked, err := os.Lstat(p)
			f.must(err)
			root, err := os.OpenRoot(f.dl)
			f.must(err)
			defer func() { _ = root.Close() }()
			purger := New(f.cfg)
			purger.renamed = func() {
				private, err := filepath.Glob(filepath.Join(filepath.Dir(p), ".jackui-removing-*"))
				f.must(err)
				tc.do(f, p, private[0])
			}
			if err := purger.unlink(t.Context(), root, "x/a.mkv", checked); (err != nil) != tc.err {
				t.Errorf("err = %v", err)
			}
			entries, err := os.ReadDir(filepath.Dir(p))
			f.must(err)
			if len(entries) != len(tc.want) {
				t.Errorf("left: %v", entries)
			}
			for pattern, content := range tc.want {
				at, _ := filepath.Glob(filepath.Join(filepath.Dir(p), pattern))
				if len(at) != 1 {
					t.Fatalf("%s: %v", pattern, at)
				}
				if got, _ := os.ReadFile(at[0]); string(got) != content {
					t.Errorf("%s holds %q", pattern, got)
				}
			}
		})
	}
}
