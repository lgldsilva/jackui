package streamer

import (
	"os"
	"strings"
	"testing"
	"time"

	"github.com/anacrolix/torrent/bencode"
	"github.com/anacrolix/torrent/metainfo"
)

const announceWithKey = "https://tracker.example/announce?passkey=SECRET"

func authoredTorrent(t *testing.T) *metainfo.MetaInfo {
	t.Helper()
	private := true
	raw, err := bencode.Marshal(metainfo.Info{Name: "a.bin", Length: 3, PieceLength: 16384, Pieces: make([]byte, 20), Private: &private})
	if err != nil {
		t.Fatal(err)
	}
	return &metainfo.MetaInfo{InfoBytes: raw, Announce: announceWithKey, CreationDate: 1_700_000_000,
		CreatedBy: "mktorrent 1.1", Comment: "from " + announceWithKey}
}

// The engine rebuilds the metainfo of a live torrent with its own author and
// comment: the cached copy must keep the real ones, over any number of adds.
func TestMetainfoFactsKeepTheAuthor(t *testing.T) {
	s, err := NewOfflineForTesting(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer s.client.Close()
	mi := authoredTorrent(t)
	h := mi.HashInfoBytes()
	if _, err := s.AddMetainfo(t.Context(), mi); err != nil {
		t.Fatal(err)
	}
	if _, err := s.AddFromCache(t.Context(), h.HexString()); err != nil {
		t.Fatal(err)
	}
	s.registerTorrent(s.active[h].t)

	f, ok := s.MetainfoFacts(h)
	want := MetainfoFacts{Comment: "from https://tracker.example", CreatedBy: "mktorrent 1.1",
		CreatedAt: time.Unix(1_700_000_000, 0).UTC(), Pieces: 1, PieceSize: 16384, Private: true, HashV1: h.HexString()}
	if !ok || f != want {
		t.Errorf("facts = %+v, want %+v", f, want)
	}
	l, ok := s.Live(h)
	if !ok || !l.Private || l.Counters.Pieces != 1 {
		t.Errorf("live = %+v, %v", l, ok)
	}
}

// Metadata that came from the swarm has no author: unknown, not the engine's.
func TestMetainfoFactsOfAMagnet(t *testing.T) {
	s := NewForTesting()
	s.metainfoDir = t.TempDir()
	h, cleanup := s.SeedActiveForTesting("magnet", time.Now())
	defer cleanup()
	live := s.active[h].t.Metainfo()
	if err := s.SaveMetainfo(&live); err != nil { // what older versions cached
		t.Fatal(err)
	}
	if f, ok := s.MetainfoFacts(h); !ok || f.Comment != "" || f.CreatedBy != "" || !f.CreatedAt.IsZero() || f.Private {
		t.Errorf("facts = %+v, %v; want no author", f, ok)
	}
	s.persistMetainfo(s.active[h].t)
	if mi := s.loadCachedMetainfo(h); mi.Comment != "" || mi.CreationDate != 0 {
		t.Errorf("cached %q %d, want no placeholder", mi.Comment, mi.CreationDate)
	}
}

func TestMetainfoFactsMemo(t *testing.T) {
	s := NewForTesting()
	s.metainfoDir = t.TempDir()
	mi := authoredTorrent(t)
	h := mi.HashInfoBytes()
	if _, ok := s.MetainfoFacts(h); ok {
		t.Error("nothing cached: want unknown")
	}
	if err := s.SaveMetainfo(mi); err != nil {
		t.Fatal(err)
	}
	first, _ := s.MetainfoFacts(h)
	path, stamp := s.metainfoPath(h), time.Now().Add(-time.Hour)
	size := func() int64 {
		fi, err := os.Stat(path)
		if err != nil {
			t.Fatal(err)
		}
		return fi.Size()
	}
	_ = os.Chtimes(path, stamp, stamp)
	_, _ = s.MetainfoFacts(h)
	if err := os.WriteFile(path, make([]byte, size()), 0o600); err != nil {
		t.Fatal(err)
	}
	_ = os.Chtimes(path, stamp, stamp)
	if f, ok := s.MetainfoFacts(h); !ok || f != first {
		t.Error("an unchanged file must not be parsed again")
	}
	_ = os.Chtimes(path, stamp, stamp.Add(time.Minute))
	if _, ok := s.MetainfoFacts(h); ok {
		t.Error("a changed file must be read again (here it is garbage)")
	}
	for i := range metainfoFactsMax + 1 {
		s.factsMemo.put(metainfo.Hash{byte(i), byte(i >> 8), 1}, mustStat(t, path), first, true)
	}
	if n := len(s.factsMemo.entries); n > metainfoFactsMax {
		t.Errorf("memo holds %d entries", n)
	}
	s.metainfoDir = ""
	if _, ok := s.MetainfoFacts(h); ok {
		t.Error("no cache: want unknown")
	}
}

func mustStat(t *testing.T, path string) os.FileInfo {
	t.Helper()
	fi, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	return fi
}

func TestFactsOfVersion2AndLongText(t *testing.T) {
	raw := []byte("d4:name1:n12:meta versioni2e12:piece lengthi16384ee")
	f, ok := factsOf(metainfo.Hash{1}, &metainfo.MetaInfo{InfoBytes: raw, Comment: strings.Repeat("é", maxMetainfoText)})
	if !ok || f.HashV1 != "" || len(f.HashV2) != 64 {
		t.Errorf("facts = %+v, %v; want only a v2 hash", f, ok)
	}
	if len(f.Comment) != maxMetainfoText {
		t.Errorf("comment has %d bytes", len(f.Comment))
	}
	if _, ok := factsOf(metainfo.Hash{}, &metainfo.MetaInfo{InfoBytes: []byte("x")}); ok {
		t.Error("an unreadable info has no facts")
	}
}
