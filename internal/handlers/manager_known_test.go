package handlers

import (
	"context"
	"os"
	"testing"

	"github.com/anacrolix/torrent/bencode"
	"github.com/anacrolix/torrent/metainfo"

	"github.com/lgldsilva/jackui/internal/dbtest"
	"github.com/lgldsilva/jackui/internal/streamer"
)

// A torrent only ever published to Drive has its .torrent on the node and no
// row in the metadata table.
func TestManagerKnown_TableThenCachedTorrent(t *testing.T) {
	ctx := context.Background()
	dir := t.TempDir()
	s, err := streamer.NewOfflineForTesting(dir)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(s.Close)
	cache, err := streamer.NewMetadataCache(dbtest.NewDB(t))
	if err != nil {
		t.Fatal(err)
	}
	s.SetMetadataCache(cache)
	raw, err := bencode.Marshal(metainfo.Info{Name: "Pack", PieceLength: 16384, Pieces: make([]byte, 20),
		Files: []metainfo.FileInfo{{Length: 1, Path: []string{"one.mkv"}}, {Length: 2, Path: []string{"Extras", "two.mkv"}}}})
	if err != nil {
		t.Fatal(err)
	}
	mi := &metainfo.MetaInfo{InfoBytes: raw}
	if err := s.SaveMetainfo(mi); err != nil {
		t.Fatal(err)
	}
	onDisk := mi.HashInfoBytes().HexString()
	if err := cache.Set(ctx, &streamer.TorrentInfo{InfoHash: mgrHashA, Name: "Recorded", Files: []streamer.FileInfo{mgrFiles(0, "a.mkv", 1, 1, 1)}}); err != nil {
		t.Fatal(err)
	}
	known, asked := ManagerKnown(s), []string{onDisk, mgrHashA, mgrHashB, "not-a-hash"}

	names, err := known.Names(ctx, asked)
	if err != nil || len(names) != 2 || names[onDisk] != "Pack" || names[mgrHashA] != "Recorded" {
		t.Errorf("Names = %v, err = %v", names, err)
	}
	metas := known.GetBatch(ctx, asked)
	if len(metas) != 2 || metas[onDisk] == nil || len(metas[onDisk].Files) != 2 || metas[onDisk].Files[1].Path != "Pack/Extras/two.mkv" || metas[onDisk].Files[1].Index != 1 {
		t.Errorf("GetBatch = %+v", metas[onDisk])
	}

	// There but unreadable is not the same as not there.
	if err := os.WriteFile(dir+"/.metainfo/"+mgrHashB+".torrent", []byte("damaged"), 0o600); err != nil {
		t.Fatal(err)
	}
	if names, err := known.Names(ctx, []string{mgrHashB}); err != nil || len(names) != 1 || names[mgrHashB] != "" {
		t.Errorf("unreadable .torrent = %v, err = %v", names, err)
	}

	// The listing is polled: a name read once is not read from disk again.
	if err := os.RemoveAll(dir + "/.metainfo"); err != nil {
		t.Fatal(err)
	}
	if names, err := known.Names(ctx, asked); err != nil || names[onDisk] != "Pack" {
		t.Errorf("second read = %v, err = %v", names, err)
	}
	gone, cancel := context.WithCancel(ctx)
	cancel()
	if _, err := known.Names(gone, asked); err == nil {
		t.Error("a failed lookup must be reported")
	}
	if ManagerKnown(nil) != nil {
		t.Error("no streamer: nothing is known")
	}
}
