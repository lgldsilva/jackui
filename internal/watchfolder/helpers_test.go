package watchfolder

import (
	"bytes"
	"context"
	"fmt"
	"os"
	"path/filepath"
	"testing"

	"github.com/anacrolix/torrent/bencode"
	"github.com/anacrolix/torrent/metainfo"
)

// torrentDoc builds a v1 torrent of n files (n == 1: single-file) named
// name, announcing to announce (may be empty).
func torrentDoc(t testing.TB, name string, n int, announce ...string) ([]byte, string) {
	t.Helper()
	const pieceLength = 16 << 10
	info := metainfo.Info{Name: name, PieceLength: pieceLength}
	var total int64
	if n == 1 {
		info.Length = 1000
		total = 1000
	} else {
		for i := range n {
			info.Files = append(info.Files, metainfo.FileInfo{Length: int64(i + 1), Path: []string{"d", fmt.Sprintf("f%03d.bin", i)}})
			total += int64(i + 1)
		}
	}
	info.Pieces = make([]byte, 20*((total+pieceLength-1)/pieceLength))
	infoBytes, err := bencode.Marshal(info)
	if err != nil {
		t.Fatal(err)
	}
	mi := metainfo.MetaInfo{InfoBytes: infoBytes}
	if len(announce) > 0 {
		mi.Announce = announce[0]
		mi.AnnounceList = metainfo.AnnounceList{announce}
	}
	var buf bytes.Buffer
	if err := mi.Write(&buf); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes(), mi.HashInfoBytes().HexString()
}

func writeFile(t testing.TB, path string, data []byte) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, data, 0o644); err != nil {
		t.Fatal(err)
	}
}

func openRoot(t testing.TB, dir string) *os.Root {
	t.Helper()
	r, err := os.OpenRoot(dir)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = r.Close() })
	return r
}

func allowAll(context.Context, string) bool { return true }
