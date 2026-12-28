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

func TestHeldPieceBytes(t *testing.T) {
	// Two 100-byte pieces and a 7-byte tail.
	for _, tc := range []struct {
		have int
		tail bool
		want int64
	}{
		{0, false, 0}, {1, false, 100}, {1, true, 7}, {2, true, 107}, {3, true, 207},
	} {
		if got := heldPieceBytes(tc.have, 100, 207, tc.tail); got != tc.want {
			t.Errorf("have=%d tail=%v: got %d, want %d", tc.have, tc.tail, got, tc.want)
		}
	}
}
