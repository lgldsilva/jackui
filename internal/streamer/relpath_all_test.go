package streamer

import (
	"bytes"
	"context"
	"os"
	"path/filepath"
	"slices"
	"testing"

	"github.com/anacrolix/torrent/metainfo"

	"github.com/lgldsilva/jackui/internal/dbtest"
)

func TestCachedFilePathsBothSources(t *testing.T) {
	var nilS *Streamer
	if nilS.CachedFilePaths(metainfo.Hash{}) != nil {
		t.Fatal("nil streamer must resolve nothing")
	}
	const hex = "eeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeee"
	s := NewForTesting()
	mc, err := NewMetadataCache(dbtest.NewDB(t))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = mc.Close() })
	s.SetMetadataCache(mc)
	if err := mc.Set(context.Background(), &TorrentInfo{InfoHash: hex, Name: "P", Files: []FileInfo{
		{Index: 0, Path: "P/a.mkv", Size: 1}, {Index: 1, Path: "P/s/b.srt", Size: 1},
	}}); err != nil {
		t.Fatal(err)
	}
	if got := s.CachedFilePaths(relpathHash(t, hex)); !slices.Equal(got, []string{"P/a.mkv", "P/s/b.srt"}) {
		t.Fatalf("cache paths = %v", got)
	}

	dir := t.TempDir()
	s.metainfoDir = dir
	piece := metainfo.HashBytes(bytes.Repeat([]byte("z"), 4))
	h := writeTestMetainfo(t, dir, metainfo.Info{
		Name: "Pack", PieceLength: 1 << 14, Pieces: piece[:],
		Files: []metainfo.FileInfo{{Path: []string{"Sub", "a"}, Length: 3}, {Path: []string{"b"}, Length: 7}},
	})
	if got := s.CachedFilePaths(h); !slices.Equal(got, []string{"Pack/Sub/a", "Pack/b"}) {
		t.Fatalf("metainfo paths = %v", got)
	}
	if got := s.CachedFilePaths(relpathHash(t, "ffffffffffffffffffffffffffffffffffffffff")); got != nil {
		t.Fatalf("unknown = %v", got)
	}
	bad := relpathHash(t, "1111111111111111111111111111111111111111")
	if err := os.WriteFile(filepath.Join(dir, bad.HexString()+".torrent"), []byte("not bencode"), 0o644); err != nil {
		t.Fatal(err)
	}
	if got := s.CachedFilePaths(bad); got != nil {
		t.Fatalf("corrupt = %v", got)
	}
}
