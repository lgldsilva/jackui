package streamer

import (
	"testing"
	"time"
)

func TestLoadedTorrentsAndCounters(t *testing.T) {
	s := NewForTesting()
	h, cleanup := s.SeedActiveForTesting("counters", time.Now())
	defer cleanup()
	s.active[h].paused = true

	lt, ok := s.LoadedTorrents()[h.HexString()]
	if !ok || !lt.Paused {
		t.Fatalf("loaded = %+v, %v; want the paused torrent", lt, ok)
	}
	if lt.Handle != (TorrentHandle{s.active[h].t}) {
		t.Error("two handles of one opening must be equal")
	}
	c := lt.Handle.Counters()
	if c.Pieces != 1 || c.Complete() || c.Downloaded != 0 {
		t.Errorf("counters = %+v, want 1 piece, not here", c)
	}
	// A handle outlives the drop: that is how the last bytes are not lost.
	s.active[h].t.Drop()
	if got := lt.Handle.Counters().Pieces; got != 1 {
		t.Errorf("after the drop, pieces = %d, want 1", got)
	}
	if (TransferCounters{}).Complete() {
		t.Error("a torrent without metadata is not complete")
	}
}
