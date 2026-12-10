package atreststorage

import (
	"path/filepath"
	"testing"

	"github.com/anacrolix/torrent/metainfo"

	"github.com/lgldsilva/jackui/internal/atrestfs"
)

// nsLayout is the boot wiring's layout over a real name namespace, recording
// every path it is asked to map.
func nsLayout(t *testing.T, root string) (*atrestfs.Namespace, func(string, bool) (string, error), *[]string) {
	t.Helper()
	ns, err := atrestfs.Open(root, handleKey(9))
	if err != nil {
		t.Fatal(err)
	}
	var asked []string
	return ns, func(abs string, dir bool) (string, error) {
		asked = append(asked, abs)
		rel, err := filepath.Rel(root, abs)
		if err != nil {
			return "", err
		}
		if dir {
			return ns.EnsureDir(rel)
		}
		return ns.EnsureFile(rel)
	}, &asked
}

// Regression: file paths were mapped from the already-PROTECTED torrent
// directory, so the namespace adopted the digests as "legacy" names and the
// listings showed digests instead of the user's directory names.
func TestLayoutMapsFilesFromThePlaintextTree(t *testing.T) {
	root := t.TempDir()
	ns, layout, asked := nsLayout(t, root)
	var replaceAsked []string
	cl, err := NewClient(Spec{
		BaseDir: filepath.Join(root, "alice"), LayoutRoot: root, ScopeKey: handleKey(9), Layout: layout,
		Replaceable: func(_, p string) bool { replaceAsked = append(replaceAsked, p); return true },
	})
	if err != nil {
		t.Fatal(err)
	}
	info, plain := testInfo(t)
	tw := openEngine(t, cl, info, metainfo.Hash{31})
	for i := 0; i < info.NumPieces(); i++ {
		writePiece(t, tw, info, plain, i)
	}
	_ = tw.Close()
	want := []string{
		filepath.Join(root, "alice", "Pack"),
		filepath.Join(root, "alice", "Pack", "a.bin"),
		filepath.Join(root, "alice", "Pack", "b.bin"),
	}
	if len(*asked) != len(want) {
		t.Fatalf("layout asked %v, want %v", *asked, want)
	}
	for i := range want {
		if (*asked)[i] != want[i] {
			t.Fatalf("layout asked %v, want %v", *asked, want)
		}
	}
	for dir, name := range map[string]string{"": "alice", "alice": "Pack"} {
		entries, err := ns.List(dir)
		if err != nil || len(entries) != 1 || entries[0].Name != name {
			t.Fatalf("List(%q) = %+v, %v; want only %q", dir, entries, err, name)
		}
	}
	if len(replaceAsked) != 0 {
		t.Fatalf("fresh containers consulted Replaceable: %v", replaceAsked)
	}
}
