package atrestfs

import (
	"errors"
	"os"
	"testing"
)

// A namespace held across a fence (a long upload, a download sink, a running
// migration) must not touch the tree once retired — not even to commit a
// container it staged before.
func TestRetiredNamespaceRefusesEverything(t *testing.T) {
	ns, _ := testNamespace(t)
	writeFile(t, ns, "dir/a.txt", []byte("a"))
	tmp, final, commit, abort, err := ns.StageFile("dir/staged.txt")
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(tmp, []byte("sealed bytes"), 0o600); err != nil {
		t.Fatal(err)
	}
	ns.Retire()
	if err := commit(); !errors.Is(err, ErrRetired) {
		t.Fatalf("commit after retire: err = %v", err)
	}
	abort()
	if _, err := os.Stat(final); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("a retired commit published the container: %v", err)
	}
	ops := map[string]error{
		"Resolve":    func() error { _, err := ns.Resolve("dir/a.txt"); return err }(),
		"EnsureFile": func() error { _, err := ns.EnsureFile("dir/b.txt"); return err }(),
		"StageFile": func() error {
			_, _, _, _, err := ns.StageFile("dir/c.txt")
			return err
		}(),
		"EnsureDir":      func() error { _, err := ns.EnsureDir("new"); return err }(),
		"List":           func() error { _, err := ns.List("dir"); return err }(),
		"Remove":         ns.Remove("dir/a.txt"),
		"Rename":         ns.Rename("dir/a.txt", "dir/z.txt"),
		"Identity":       func() error { _, err := ns.Identity("dir"); return err }(),
		"RemovePartial":  func() error { _, err := ns.RemovePartial("dir/a.txt"); return err }(),
		"RemoveEmptyDir": func() error { _, err := ns.RemoveEmptyDir("dir"); return err }(),
	}
	for name, err := range ops {
		if !errors.Is(err, ErrRetired) {
			t.Errorf("%s after retire: err = %v", name, err)
		}
	}
}
