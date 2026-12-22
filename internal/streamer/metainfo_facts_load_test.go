package streamer

import (
	"bytes"
	"context"
	"os"
	"runtime"
	"sync"
	"testing"
	"time"

	"github.com/anacrolix/torrent/bencode"
	"github.com/anacrolix/torrent/metainfo"

	"github.com/lgldsilva/jackui/internal/torrentcap"
)

const largePieces = 300_000

// largeCached caches a torrent just above torrentcap.LargeThreshold (6 MB).
func largeCached(t *testing.T, s *Streamer) metainfo.Hash {
	t.Helper()
	raw, err := bencode.Marshal(metainfo.Info{Name: "big", Length: largePieces * 16384, PieceLength: 16384, Pieces: make([]byte, 20*largePieces)})
	if err != nil {
		t.Fatal(err)
	}
	mi := &metainfo.MetaInfo{InfoBytes: raw}
	if err := s.SaveMetainfo(mi); err != nil {
		t.Fatal(err)
	}
	return mi.HashInfoBytes()
}

// holdGate takes every slot for large files until open is called.
func holdGate(t *testing.T) (open func()) {
	t.Helper()
	var releases []func()
	for range 2 {
		release, err := torrentcap.AcquireLarge(t.Context(), torrentcap.MaxBytes)
		if err != nil {
			t.Fatal(err)
		}
		releases = append(releases, release)
	}
	return func() {
		for _, release := range releases {
			release()
		}
	}
}

// Panels opened at once on a large torrent parse it once.
func TestMetainfoFactsOneParseForAll(t *testing.T) {
	s := NewForTesting()
	s.metainfoDir = t.TempDir()
	h := largeCached(t, s)
	parse := func(panels int) uint64 {
		s.factsMemo = metainfoFactsMemo{}
		open := holdGate(t) // so that all of them come before the first is done
		var before, after runtime.MemStats
		runtime.ReadMemStats(&before)
		var wg sync.WaitGroup
		for range panels {
			wg.Go(func() {
				if f, ok := s.MetainfoFacts(h); !ok || f.Pieces != largePieces {
					t.Errorf("facts = %+v, %v", f, ok)
				}
			})
		}
		time.Sleep(50 * time.Millisecond)
		open()
		wg.Wait()
		runtime.ReadMemStats(&after)
		return after.TotalAlloc - before.TotalAlloc
	}
	if one, eight := parse(1), parse(8); eight > 2*one {
		t.Errorf("8 panels allocated %d bytes, one %d", eight, one)
	}
}

// Large files wait for their turn with every other large .torrent.
func TestMetainfoFactsRespectsTheParseGate(t *testing.T) {
	defer func(d time.Duration) { factsWait = d }(factsWait)
	factsWait = 20 * time.Millisecond
	s := NewForTesting()
	s.metainfoDir = t.TempDir()
	h := largeCached(t, s)
	defer holdGate(t)()
	if _, ok := s.MetainfoFacts(h); ok {
		t.Error("parsed past a full gate")
	}
}

// Decoding the info is the costly part: the turn lasts until it is done.
func TestParseKeepsItsTurnUntilUsed(t *testing.T) {
	s := NewForTesting()
	s.metainfoDir = t.TempDir()
	f, err := os.Open(s.metainfoPath(largeCached(t, s)))
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = f.Close() }()
	other, err := torrentcap.AcquireLarge(t.Context(), torrentcap.MaxBytes)
	if err != nil {
		t.Fatal(err)
	}
	defer other()
	third := func() error {
		ctx, cancel := context.WithTimeout(t.Context(), 20*time.Millisecond)
		defer cancel()
		release, err := torrentcap.AcquireLarge(ctx, torrentcap.MaxBytes)
		if err == nil {
			release()
		}
		return err
	}
	if err := parseInTurn(t.Context(), f, func(*metainfo.MetaInfo) error {
		if third() == nil {
			t.Error("the turn ended before the metainfo was used")
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	if err := third(); err != nil {
		t.Errorf("the turn did not end: %v", err)
	}
}

// A file that cannot be read is not read again by every poll, but is later.
func TestMetainfoFactsRemembersFailuresBriefly(t *testing.T) {
	defer func(d time.Duration) { factsRetryAfter = d }(factsRetryAfter)
	factsRetryAfter = 300 * time.Millisecond
	s := NewForTesting()
	s.metainfoDir = t.TempDir()
	mi := authoredTorrent(t)
	h := mi.HashInfoBytes()
	var doc bytes.Buffer
	if err := mi.Write(&doc); err != nil {
		t.Fatal(err)
	}
	stamp := time.Now().Add(-time.Hour)
	put := func(data []byte) {
		t.Helper()
		if err := os.WriteFile(s.metainfoPath(h), data, 0o600); err != nil {
			t.Fatal(err)
		}
		_ = os.Chtimes(s.metainfoPath(h), stamp, stamp)
	}
	put(make([]byte, doc.Len()))
	if _, ok := s.MetainfoFacts(h); ok {
		t.Fatal("garbage has no facts")
	}
	put(doc.Bytes())
	if _, ok := s.MetainfoFacts(h); ok {
		t.Error("a failure must be remembered")
	}
	time.Sleep(factsRetryAfter)
	if _, ok := s.MetainfoFacts(h); !ok {
		t.Error("but only briefly")
	}
}
