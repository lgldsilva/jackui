package streamer

import (
	"bytes"
	"os"
	"path/filepath"
	"testing"

	"github.com/anacrolix/torrent/bencode"
	"github.com/anacrolix/torrent/metainfo"
)

// newEmptyFilesFixture is a pack with empty files at the start and in the
// middle of a piece shared by its two files with content.
func newEmptyFilesFixture(t *testing.T) packFixture {
	t.Helper()
	files := []struct {
		path    []string
		content []byte
	}{
		{[]string{"0-empty.txt"}, nil},
		{[]string{"a.mkv"}, bytes.Repeat([]byte("A0123456789"), 4)[:40]},
		{[]string{"sub", "b-empty.nfo"}, nil},
		{[]string{"sub", "c.mkv"}, bytes.Repeat([]byte("cdefghij"), 7)[:53]},
	}
	info := &metainfo.Info{Name: "Pack", PieceLength: 16}
	f := packFixture{info: info}
	for _, file := range files {
		info.Files = append(info.Files, metainfo.FileInfo{Path: file.path, Length: int64(len(file.content))})
		f.content = append(f.content, file.content)
	}
	f.whole = bytes.Join(f.content, nil)
	for rest := f.whole; len(rest) > 0; {
		n := min(len(rest), int(info.PieceLength))
		h := metainfo.HashBytes(rest[:n])
		info.Pieces = append(info.Pieces, h[:]...)
		rest = rest[n:]
	}
	ib, err := bencode.Marshal(info)
	if err != nil {
		t.Fatal(err)
	}
	f.mi = &metainfo.MetaInfo{InfoBytes: ib}
	return f
}

// The Drive copy of a pack never holds its empty files and the mount is
// read-only: the torrent opens, verifies whole and touches nothing there.
func TestRelocatedPack_EmptyFilesMissingFromAReadOnlyMount(t *testing.T) {
	f := newEmptyFilesFixture(t)
	layout := f.driveLayout(t, nil, map[int]bool{0: true, 2: true})
	root := filepath.Dir(layout[1])
	dirs := []string{filepath.Join(root, "sub"), root}
	for _, d := range dirs {
		if err := os.Chmod(d, 0o555); err != nil { //nolint:gosec // a read-only directory, like the mount
			t.Fatal(err)
		}
	}
	t.Cleanup(func() {
		for _, d := range dirs {
			_ = os.Chmod(d, 0o755) //nolint:gosec // so TempDir can remove it
		}
	})
	tor := f.addRelocated(t, layout)
	waitComplete(tor)
	if tor.BytesMissing() != 0 {
		t.Fatalf("missing %d bytes, pieces %v", tor.BytesMissing(), pieceComplete(tor))
	}
	for _, name := range []string{"0-empty.txt", filepath.Join("sub", "b-empty.nfo")} {
		if _, err := os.Lstat(filepath.Join(root, name)); !os.IsNotExist(err) {
			t.Fatalf("%s created on the mount (%v)", name, err)
		}
	}
	assertUnchanged(t, layout, map[int][]byte{1: f.content[1], 3: f.content[3]})
}
