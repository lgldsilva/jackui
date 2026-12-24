package streamer

import (
	"bytes"
	"context"
	"errors"
	"math/rand/v2"
	"os"
	"path/filepath"
	"testing"

	"github.com/anacrolix/torrent/metainfo"
	"github.com/anacrolix/torrent/storage"
)

// borderFixture opens a relocated torrent whose files have the given lengths;
// the ones in relocated live on the bulk disk with their true content.
func borderFixture(t *testing.T, lengths []int, relocated map[int]bool) (*metainfo.Info, storage.TorrentImpl, []byte, map[int]string) {
	t.Helper()
	const pl = 16
	bulk, layout := t.TempDir(), map[int]string{}
	info := &metainfo.Info{Name: "T", PieceLength: pl}
	var whole []byte
	for i, n := range lengths {
		b := make([]byte, n)
		for j := range b {
			b[j] = byte(1 + rand.IntN(255))
		}
		whole = append(whole, b...)
		name := string(rune('a'+i)) + ".mkv"
		info.Files = append(info.Files, metainfo.FileInfo{Length: int64(n), Path: []string{name}})
		if relocated[i] {
			layout[i] = filepath.Join(bulk, name)
			selWrite(t, layout[i], b)
		}
	}
	info.Pieces = make([]byte, 20*((len(whole)+pl-1)/pl))
	s := &Streamer{cfg: Config{DataDir: t.TempDir()}}
	s.SetFileLayoutResolver(func(metainfo.Hash, []string) map[int]string { return layout })
	ti, err := s.relocatedStorage(info, metainfo.Hash{}).OpenTorrent(context.Background(), info, metainfo.Hash{})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = ti.Close() })
	return info, ti, whole, layout
}

// Whatever the file sizes and the selection, writing the torrent's true data
// chunk by chunk makes every piece that is not wholly selected readable, and
// leaves the selected files as they were.
func TestBorderPiece_TrueDataIsAcceptedAndNeverTouchesRelocatedFiles(t *testing.T) {
	for range 150 {
		var lengths []int
		relocated, last := map[int]bool{}, 0
		for i := range 2 + rand.IntN(6) {
			lengths = append(lengths, rand.IntN(40))
			relocated[i] = rand.IntN(2) == 0
		}
		last = len(lengths)
		lengths = append(lengths, 5) // at least one relocated file with data
		relocated[last] = true
		info, ti, whole, layout := borderFixture(t, lengths, relocated)
		for i := range info.NumPieces() {
			piece, begin := openPiece(ti, info, i), i*16
			_, locked := piece.(gatedPiece).PieceImpl.(readOnlyPiece)
			data := whole[begin:min(begin+16, len(whole))]
			for off := 0; off < len(data); {
				n := min(1+rand.IntN(7), len(data)-off)
				got, err := piece.WriteAt(data[off:off+n], int64(off))
				if locked {
					if got != 0 || !errors.Is(err, errRelocatedReadOnly) {
						t.Fatalf("%v %v: write into selected piece %d = %d, %v", lengths, relocated, i, got, err)
					}
				} else if got != n || err != nil {
					t.Fatalf("%v %v: write into piece %d = %d, %v", lengths, relocated, i, got, err)
				}
				off += n
			}
			back := make([]byte, len(data))
			if n, _ := piece.ReadAt(back, 0); n != len(data) || !bytes.Equal(back, data) {
				t.Fatalf("%v %v: piece %d reads %v, want %v", lengths, relocated, i, back, data)
			}
		}
		off := 0
		for i, n := range lengths {
			if p := layout[i]; p != "" {
				if got, err := os.ReadFile(p); err != nil || !bytes.Equal(got, whole[off:off+n]) {
					t.Fatalf("%v %v: relocated file %d changed (%v)", lengths, relocated, i, err)
				}
			}
			off += n
		}
	}
}

// Data that differs from the relocated half is refused before anything is
// written, on either side of the border.
func TestBorderPiece_RefusesDataThatDiffersFromTheRelocatedFile(t *testing.T) {
	for name, relocated := range map[string]map[int]bool{"selected first": {0: true}, "selected last": {1: true}} {
		t.Run(name, func(t *testing.T) {
			info, ti, whole, layout := borderFixture(t, []int{8, 8}, relocated)
			piece := openPiece(ti, info, 0)
			bad := bytes.Clone(whole)
			for i := range layout {
				bad[i*8+3] ^= 0xff
			}
			if n, err := piece.WriteAt(bad, 0); n != 0 || !errors.Is(err, errRelocatedReadOnly) {
				t.Fatalf("WriteAt = %d, %v", n, err)
			}
			back := make([]byte, 16)
			if n, _ := piece.ReadAt(back, 0); n == 16 {
				t.Fatalf("the other file was written: %v", back)
			}
		})
	}
}

func TestCacheFilePath(t *testing.T) {
	dir := t.TempDir()
	info := &metainfo.Info{Name: "T", PieceLength: 16, Files: []metainfo.FileInfo{
		{Length: 1, Path: []string{"new.mkv"}},
		{Length: 1, Path: []string{"whole.mkv"}},
		{Length: 0, Path: []string{"empty"}},
		{Length: 1, Path: []string{"odd"}},
		{Length: 1, Path: []string{"odd.part"}},
	}}
	selWrite(t, filepath.Join(dir, "T", "whole.mkv"), []byte("x"))
	want := []string{"new.mkv.part", "whole.mkv", "empty", "odd", "odd.part.part"}
	for backend, want := range map[string][]string{"": want, "mmap": {"new.mkv", "whole.mkv", "empty", "odd", "odd.part"}} {
		s := &Streamer{cfg: Config{DataDir: dir, StorageBackend: backend}}
		mk := s.layoutFilePathMaker(info, nil, nil)
		for i, f := range info.UpvertedFiles() {
			got := "/" + mk(storage.FilePathMakerOpts{Info: info, File: &f})
			if got != filepath.Join(dir, "T", want[i]) {
				t.Errorf("backend %q, file %d: %s, want %s", backend, i, got, want[i])
			}
		}
	}
}
