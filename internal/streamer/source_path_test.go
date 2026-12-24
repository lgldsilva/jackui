package streamer

import (
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/anacrolix/torrent/metainfo"
)

func TestSourcePathTellsWhatTheHandleReads(t *testing.T) {
	s, err := NewOfflineForTesting(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	h, stop := s.SeedActiveForTesting("pack", time.Now())
	defer stop()
	want := func(when string, hash metainfo.Hash, index int, src Source, paths int, ok bool) {
		t.Helper()
		if got := s.SourcePath(hash, index); got != src {
			t.Errorf("%s: %+v, want %+v", when, got, src)
		}
		if got, known := s.SourcePaths(hash); len(got) != paths || known != ok {
			t.Errorf("%s: paths %v, known %v", when, got, known)
		}
	}
	s.mu.Lock()
	tor := s.active[h].t
	s.mu.Unlock()

	s.sources.forget(h)
	want("nothing recorded", h, 0, Source{State: SourceUnknown}, 0, false)
	want("inactive", metainfo.Hash{1}, 0, Source{}, 0, true)

	s.sources.set(tor, nil)
	want("piece cache", h, 0, Source{State: SourceCache}, 0, true)

	file := filepath.Join(t.TempDir(), "f")
	if err := os.WriteFile(file, make([]byte, tor.Info().UpvertedFiles()[0].Length), 0o600); err != nil {
		t.Fatal(err)
	}
	s.SetFileLayoutResolver(func(metainfo.Hash, []string) map[int]string { return map[int]string{0: file} })
	st := s.relocatedStorage(tor.Info(), h)
	if st == nil {
		t.Fatal("no relocated storage")
	}
	s.sources.set(tor, st)
	want("finished file", h, 0, Source{State: SourceDisk, Path: file}, 1, true)
	want("no such file", h, 99, Source{State: SourceCache}, 1, true)
	want("negative index", h, -1, Source{State: SourceCache}, 1, true)

	var none *Streamer
	if got := none.SourcePath(h, 0); got.State != SourceInactive {
		t.Errorf("no streamer: %+v", got)
	}
}
