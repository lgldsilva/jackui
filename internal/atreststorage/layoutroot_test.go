package atreststorage

import (
	"bytes"
	"context"
	"errors"
	"os"
	"path/filepath"
	"testing"

	"github.com/anacrolix/torrent/metainfo"

	"github.com/lgldsilva/jackui/internal/atrest"
)

// A real name layout replaces every plaintext segment, BaseDir's included, so
// the mapped paths live under the mount root and not under BaseDir. The
// adapter must accept them there and still refuse anything outside the root.
func TestLayoutRootContainsMappedPaths(t *testing.T) {
	root := t.TempDir()
	base := filepath.Join(root, "alice", "Movies")
	opaque := func(abs string, dir bool) (string, error) {
		rel, _ := filepath.Rel(root, abs)
		return filepath.Join(root, "x"+filepath.Base(filepath.Dir(rel))+"_"+filepath.Base(rel)), nil
	}
	key := bytes.Repeat([]byte{1}, atrest.KeySize)
	info, plain := testInfo(t)

	// Without LayoutRoot the mapped dir is "outside" BaseDir and refused.
	cl, err := NewClient(Spec{BaseDir: base, ScopeKey: key, Layout: opaque})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := cl.OpenTorrent(context.Background(), info, metainfo.Hash{1}); !errors.Is(err, ErrLayout) {
		t.Fatalf("OpenTorrent without root = %v, want ErrLayout", err)
	}

	cl, err = NewClient(Spec{BaseDir: base, LayoutRoot: root, ScopeKey: key, Layout: opaque})
	if err != nil {
		t.Fatal(err)
	}
	tw := openEngine(t, cl, info, metainfo.Hash{1})
	for i := 0; i < info.NumPieces(); i++ {
		writePiece(t, tw, info, plain, i)
	}
	_ = tw.Close()
	if _, err := os.Stat(base); !os.IsNotExist(err) {
		t.Fatalf("the plaintext base dir was created: %v", err)
	}

	// A layout escaping the root is still refused.
	escape := func(abs string, dir bool) (string, error) { return filepath.Join(filepath.Dir(root), "escaped"), nil }
	cl, err = NewClient(Spec{BaseDir: base, LayoutRoot: root, ScopeKey: key, Layout: escape})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := cl.OpenTorrent(context.Background(), info, metainfo.Hash{1}); !errors.Is(err, ErrLayout) {
		t.Fatalf("escaping layout = %v, want ErrLayout", err)
	}
}

func TestLayoutRootMustContainBaseDir(t *testing.T) {
	key := bytes.Repeat([]byte{1}, atrest.KeySize)
	root := t.TempDir()
	if _, err := NewClient(Spec{BaseDir: t.TempDir(), LayoutRoot: root, ScopeKey: key}); !errors.Is(err, ErrLayout) {
		t.Fatalf("base outside root = %v, want ErrLayout", err)
	}
	if _, err := NewClient(Spec{BaseDir: root, LayoutRoot: root, ScopeKey: key}); err != nil {
		t.Fatalf("base == root refused: %v", err)
	}
}
