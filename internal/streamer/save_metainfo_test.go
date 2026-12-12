package streamer

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/anacrolix/torrent/metainfo"
)

func tinyMetainfo(t *testing.T) *metainfo.MetaInfo {
	t.Helper()
	info := "d6:lengthi1024e4:name9:movie.mp412:piece lengthi16384e6:pieces20:" + strings.Repeat("\x00", 20) + "e"
	mi, err := metainfo.Load(bytes.NewReader([]byte("d8:announce22:http://t.example/a/key4:info" + info + "e")))
	if err != nil {
		t.Fatal(err)
	}
	return mi
}

func TestSaveMetainfoPersistsAndVerifies(t *testing.T) {
	dir := t.TempDir()
	s := &Streamer{metainfoDir: dir}
	mi := tinyMetainfo(t)
	if err := s.SaveMetainfo(mi); err != nil {
		t.Fatalf("SaveMetainfo: %v", err)
	}
	got := s.loadCachedMetainfo(mi.HashInfoBytes())
	if got == nil || got.HashInfoBytes() != mi.HashInfoBytes() {
		t.Fatal("saved metainfo must load back with the same infohash")
	}
	left, _ := filepath.Glob(filepath.Join(dir, ".tmp-*"))
	if len(left) != 0 {
		t.Fatalf("temp files left behind: %v", left)
	}
}

func TestSaveMetainfoFailsWithoutDir(t *testing.T) {
	if err := (&Streamer{}).SaveMetainfo(tinyMetainfo(t)); err == nil {
		t.Fatal("no metainfo dir must be an error, not a silent no-op")
	}
	if err := (&Streamer{metainfoDir: t.TempDir()}).SaveMetainfo(nil); err == nil {
		t.Fatal("nil metainfo must be refused")
	}
}

func TestSaveMetainfoFailsOnUnwritableDir(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "missing")
	if err := (&Streamer{metainfoDir: dir}).SaveMetainfo(tinyMetainfo(t)); err == nil {
		t.Fatal("a missing dir must fail")
	}
	if _, err := os.Stat(dir); err == nil {
		t.Fatal("SaveMetainfo must not create the cache dir")
	}
}

// A cached entry is never replaced: another indexer's .torrent of the same
// infohash must not swap the trackers (or passkey) re-seeds announce to.
func TestSaveMetainfoKeepsAnExistingEntry(t *testing.T) {
	dir := t.TempDir()
	s := &Streamer{metainfoDir: dir}
	mi := tinyMetainfo(t)
	if err := s.SaveMetainfo(mi); err != nil {
		t.Fatal(err)
	}
	other := *mi
	other.Announce = "http://other.example/announce"
	if err := s.SaveMetainfo(&other); err != nil {
		t.Fatal(err)
	}
	if got := s.loadCachedMetainfo(mi.HashInfoBytes()); got == nil || got.Announce != mi.Announce {
		t.Fatalf("the cached trackers were replaced: %+v", got)
	}
}

// An entry without trackers (a bare magnet add) is replaced by one with.
func TestSaveMetainfoReplacesATrackerlessEntry(t *testing.T) {
	s := &Streamer{metainfoDir: t.TempDir()}
	mi := tinyMetainfo(t)
	bare := *mi
	bare.Announce = ""
	if err := s.SaveMetainfo(&bare); err != nil {
		t.Fatal(err)
	}
	if err := s.SaveMetainfo(mi); err != nil {
		t.Fatal(err)
	}
	if got := s.loadCachedMetainfo(mi.HashInfoBytes()); got == nil || got.Announce != mi.Announce {
		t.Fatalf("a tracker-less entry must be replaced: %+v", got)
	}
}
