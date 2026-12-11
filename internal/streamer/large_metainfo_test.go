package streamer

import (
	"context"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/anacrolix/torrent/bencode"
	"github.com/anacrolix/torrent/metainfo"
)

// largePrivateMetainfo shapes a .torrent like the one behind the 11/12
// "torrent file too large" report (private, 190k files, 19.6 MiB, 2 MiB
// pieces): an info dict above the 16 MiB anacrolix caps for metadata fetched
// FROM PEERS (maxMetadataSize).
func largePrivateMetainfo(t *testing.T, files int) *metainfo.MetaInfo {
	t.Helper()
	const pieceLen = 2 << 20
	const fileLen = 160 << 10
	priv := true
	info := metainfo.Info{Name: "Big Pack", PieceLength: pieceLen, Private: &priv}
	pad := strings.Repeat("x", 140)
	for i := range files {
		info.Files = append(info.Files, metainfo.FileInfo{
			Length: fileLen,
			Path:   []string{fmt.Sprintf("dir%04d", i/1000), fmt.Sprintf("%s-episode-%06d.mkv", pad, i)},
		})
	}
	total := int64(files) * fileLen
	info.Pieces = make([]byte, 20*((total+pieceLen-1)/pieceLen))
	ib, err := bencode.Marshal(info)
	if err != nil {
		t.Fatal(err)
	}
	return &metainfo.MetaInfo{InfoBytes: ib}
}

// After add-file accepts a big .torrent, the add itself must work: the 16 MiB
// anacrolix bound (maxMetadataSize) only applies to metadata exchanged with
// peers (ut_metadata), not to an info the caller already holds. The node's
// .metainfo cache must keep it too, so a restart/re-seed reuses it.
func TestAddMetainfo_InfoAbove16MiB(t *testing.T) {
	if testing.Short() {
		t.Skip("builds a ~17 MiB metainfo with 100k files")
	}
	s, err := newTestStreamer(t, Config{DataDir: t.TempDir(), MetadataWait: 30 * time.Second})
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	t.Cleanup(s.Close)

	const files = 100_000
	mi := largePrivateMetainfo(t, files)
	if len(mi.InfoBytes) <= 16<<20 {
		t.Fatalf("fixture info is %d bytes, want > 16 MiB", len(mi.InfoBytes))
	}
	info, err := s.AddMetainfo(context.Background(), mi)
	if err != nil {
		t.Fatalf("AddMetainfo: %v", err)
	}
	if info.InfoHash != mi.HashInfoBytes().HexString() || len(info.Files) != files {
		t.Fatalf("got hash %s with %d files, want %s with %d", info.InfoHash, len(info.Files), mi.HashInfoBytes().HexString(), files)
	}
	cached := s.loadCachedMetainfo(mi.HashInfoBytes())
	if cached == nil || len(cached.InfoBytes) != len(mi.InfoBytes) {
		t.Fatalf("metainfo cache did not keep the %d-byte info", len(mi.InfoBytes))
	}
}
