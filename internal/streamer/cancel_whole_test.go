package streamer

import (
	"testing"

	"github.com/anacrolix/torrent"
	"github.com/anacrolix/torrent/metainfo"
)

func TestCancelWholeDownload(t *testing.T) {
	f := newSelFixture(t, 1)
	tor := f.activate(t)
	if f.s.CancelWholeDownload(metainfo.Hash{1}) != nil || f.s.CancelWholeDownload(f.hash) != nil {
		t.Fatal("only a torrent wanted whole can be released")
	}
	f.s.SetWholeWanted(f.hash, true)
	tor.DownloadAll()
	if tor.PieceState(0).Priority == torrent.PiecePriorityNone {
		t.Fatal("the fixture must want its pieces")
	}
	if got := f.s.CancelWholeDownload(f.hash); got != tor {
		t.Fatalf("released handle = %p, want %p", got, tor)
	}
	for i := range tor.NumPieces() {
		if p := tor.PieceState(i).Priority; p != torrent.PiecePriorityNone {
			t.Errorf("piece %d is still wanted: %v", i, p)
		}
	}
	if f.s.CancelWholeDownload(f.hash) != nil {
		t.Error("a second release found the mark again")
	}
}
