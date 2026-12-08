package streamer

import (
	"bytes"
	"os"
	"testing"
	"time"

	"github.com/anacrolix/torrent"
	"github.com/anacrolix/torrent/bencode"
	"github.com/anacrolix/torrent/metainfo"

	"github.com/lgldsilva/jackui/internal/boundedfs"
)

// An add that hits an already-active handle (a stream opened on the cache
// storage) gets that handle back: it is NOT relocated, whatever storage the
// new spec carried. Dropping the handle forgets it.
func TestIsRelocatedIgnoresAnAddOnAnExistingHandle(t *testing.T) {
	want := bytes.Repeat([]byte("0123456789abcdef"), 64)
	s, info, _ := relocatedFixture(t, want, want)
	ib, err := bencode.Marshal(info)
	if err != nil {
		t.Fatal(err)
	}
	mi := &metainfo.MetaInfo{InfoBytes: ib}
	h := mi.HashInfoBytes()
	cfg := torrent.NewDefaultClientConfig()
	cfg.DataDir = s.cfg.DataDir
	cfg.NoDHT, cfg.DisableTrackers, cfg.ListenPort = true, true, 0
	cl, err := torrent.NewClient(cfg)
	if err != nil {
		t.Fatal(err)
	}
	defer cl.Close()
	s.client = cl
	s.active = map[metainfo.Hash]*entry{}

	streaming, _, err := cl.AddTorrentSpec(torrent.TorrentSpecFromMetaInfo(mi)) // cache storage
	if err != nil {
		t.Fatal(err)
	}
	s.active[h] = &entry{t: streaming}
	got, err := s.addCachedMetainfo(mi, h, nil)
	if err != nil || got != streaming {
		t.Fatalf("add = %v, %v", got, err)
	}
	if s.IsRelocated(h) {
		t.Fatal("an existing cache-storage handle was reported relocated")
	}

	s.Drop(h)
	got, err = s.addCachedMetainfo(mi, h, nil)
	if err != nil || got == streaming {
		t.Fatalf("re-add after drop = %v, %v", got, err)
	}
	s.active[h] = &entry{t: got}
	if !s.IsRelocated(h) {
		t.Fatal("a fresh add on the relocated storage must be reported")
	}
	s.Drop(h)
	s.mu.Lock()
	n := len(s.relocatedTorrents)
	s.mu.Unlock()
	if n != 0 {
		t.Fatalf("a dropped handle is still retained (%d)", n)
	}
}

// A hung stat on the Drive mount must not hang the activation: past the
// deadline the file counts as missing and the torrent opens on the cache
// storage.
func TestRelocatedStorageBoundsMountStats(t *testing.T) {
	want := bytes.Repeat([]byte("0123456789abcdef"), 64)
	s, info, _ := relocatedFixture(t, want, want)
	release := make(chan struct{})
	defer close(release)
	hang := func(string) (os.FileInfo, error) { <-release; return nil, nil }
	s.mountFS = boundedfs.NewWith(20*time.Millisecond, hang, hang)
	start := time.Now()
	if st := s.relocatedStorage(info, metainfo.Hash{}); st != nil {
		t.Fatal("a hung mount must not relocate the torrent")
	}
	s.fileLayoutResolver = func(metainfo.Hash, []string) map[int]string { return map[int]string{0: "/mnt/x"} }
	if layout := s.relocatedLayout(info, metainfo.Hash{}); len(layout) != 0 {
		t.Fatalf("layout = %v", layout)
	}
	if time.Since(start) > 2*time.Second {
		t.Fatal("the stat deadline was not honoured")
	}
}
