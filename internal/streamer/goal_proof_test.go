package streamer

import (
	"testing"
	"time"

	"github.com/anacrolix/torrent"
	"github.com/anacrolix/torrent/metainfo"
)

func TestGoalCoverage(t *testing.T) {
	info := &metainfo.Info{PieceLength: 4, Files: []metainfo.FileInfo{{Length: 2}, {Length: 2}, {Length: 4}}}
	runs := torrent.PieceStateRuns{{Length: 2}}
	runs[0].Ok = true
	runs[0].Complete = true
	g := &seedGate{files: map[int]pieceSpan{0: {0, 1}, 2: {1, 2}}, selected: []bool{true, false}}
	_, valid := goalCoverage(info, runs, g)
	if !valid[0] || valid[1] || valid[2] {
		t.Fatal(valid)
	}
	runs[0].Marking = true
	_, valid = goalCoverage(info, runs, nil)
	if valid[0] {
		t.Fatal("marking")
	}
}

func TestGoalCurrentOpening(t *testing.T) {
	s := NewForTesting()
	h, cleanup := s.SeedActiveForTesting("goal", time.Now())
	defer cleanup()
	l := s.LoadedTorrents()[h.HexString()]
	p := s.GoalProof(l)
	if p.Current == nil || !p.Current() || p.Amigos {
		t.Fatal(p)
	}
	s.mu.Lock()
	s.active[h].ghost = true
	s.mu.Unlock()
	if p.Current() {
		t.Fatal("known missing data")
	}
}
