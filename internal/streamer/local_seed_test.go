package streamer

import (
	"github.com/anacrolix/torrent"
	"github.com/anacrolix/torrent/bencode"
	"github.com/anacrolix/torrent/metainfo"
	"os"
	"path/filepath"
	"testing"
)

func TestLocalSeedSelection(t *testing.T) {
	s := &Streamer{}
	s.cfg.DataDir = t.TempDir()
	path := filepath.Join(t.TempDir(), "copy")
	if err := os.WriteFile(path, []byte("data"), 0600); err != nil {
		t.Fatal(err)
	}
	info := &metainfo.Info{Files: []metainfo.FileInfo{{Length: 4}, {Length: 4}, {Length: 3}}}
	for _, tc := range []struct {
		present, index int
		want           bool
	}{
		{1, 1, true}, {0, 1, false}, {1, 0, false}, {1, -2, false}, {2, 2, false}, {0, 0, true}, {0, 3, false}, {0, -1, false},
	} {
		if s.hasLocalSelection(info, map[int]string{tc.present: path}, tc.index) != tc.want {
			t.Fatal(tc)
		}
	}
}

func TestLocalSeedPartialLifecycle(t *testing.T) {
	info, files := manyFileInfo(t, t.TempDir(), 4)
	raw, err := bencode.Marshal(info)
	if err != nil {
		t.Fatal(err)
	}
	mi := metainfo.MetaInfo{InfoBytes: raw, AnnounceList: [][]string{{"https://allowed.test/a", "https://other.test/a"}}}
	h := mi.HashInfoBytes()
	cfg := torrent.NewDefaultClientConfig()
	cfg.DataDir = t.TempDir()
	cfg.NoDHT, cfg.DisableTrackers, cfg.ListenPort = true, true, 0
	cl, err := torrent.NewClient(cfg)
	if err != nil {
		t.Fatal(err)
	}
	defer cl.Close()
	s := &Streamer{client: cl, metainfoDir: t.TempDir(), active: map[metainfo.Hash]*entry{}}
	s.cfg.DataDir = cfg.DataDir
	s.SetFileLayoutResolver(func(metainfo.Hash, []string) map[int]string { return map[int]string{3: files[3]} })
	doc, err := bencode.Marshal(mi)
	if err != nil {
		t.Fatal(err)
	}
	if err = os.WriteFile(s.metainfoPath(h), doc, 0600); err != nil {
		t.Fatal(err)
	}
	yes := func() bool { return true }
	if new(Streamer).StartLocalSeed(h, 3, yes) || s.StartLocalSeed(metainfo.Hash{}, 3, yes) {
		t.Fatal("started with no client or missing metainfo")
	}
	if s.StartLocalSeed(h, 3, yes) {
		t.Fatal("empty list allowed a seed")
	}
	s.SetSeedTrackers([]string{"allowed.test"})
	if s.StartLocalSeed(h, 0, yes) || s.StartLocalSeed(h, 3, func() bool { return false }) {
		t.Fatal("invalid seed accepted")
	}
	if _, ok := cl.Torrent(h); ok {
		t.Fatal("failed start leaked a torrent")
	}
	if !s.StartLocalSeed(h, 3, yes) || !s.IsRelocated(h) || !s.IsSeedPinned(h) {
		t.Fatal("file 3 not seeded")
	}
	before, _ := cl.Torrent(h)
	handle, _ := cl.Torrent(h)
	if got := announcesOf(handle); len(got) != 1 || got[0] != "https://allowed.test/a" {
		t.Fatal("unexpected seed trackers")
	}
	if s.StartLocalSeed(h, 3, yes) {
		t.Fatal("existing handle must not be replaced")
	}
	if after, ok := cl.Torrent(h); !ok || after != before {
		t.Fatal("existing handle dropped")
	}
	s.SetSeedTrackers(nil)
	if s.IsSeedPinned(h) {
		t.Fatal("removed tracker still pinned")
	}
}
