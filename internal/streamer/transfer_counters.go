package streamer

import (
	"time"

	"github.com/anacrolix/torrent"
	"github.com/anacrolix/torrent/metainfo"
)

// TorrentHandle is one opening of a torrent in the client. Its counters start
// at 0 with each opening and stay readable after the torrent is dropped, so
// whoever keeps the handle can still read the final values. Comparable: two
// openings of the same torrent are different handles.
type TorrentHandle struct{ t *torrent.Torrent }

// TransferCounters is a snapshot of one handle's cumulative payload counters
// and swarm gauges.
type TransferCounters struct {
	Downloaded, Uploaded int64
	// Wasted is downloaded payload the torrent had no use for: chunks received
	// twice or after a cancel.
	Wasted    int64
	HeldBytes int64 // capacity of complete pieces, not cumulative traffic
	// ConnectedPeers includes ConnectedSeeds.
	ConnectedSeeds, ConnectedPeers int
	PiecesHave, Pieces             int // Pieces is 0 while the metadata is unknown
}

// Complete reports whether every piece of the torrent is here.
func (c TransferCounters) Complete() bool { return c.Pieces > 0 && c.PiecesHave == c.Pieces }

// Counters reads the handle's counters: O(connections), no file or piece walk.
// It takes the torrent client's lock, so never call it under another one.
func (h TorrentHandle) Counters() TransferCounters {
	return countersOf(h.t, h.t.Stats())
}

func countersOf(t *torrent.Torrent, st torrent.TorrentStats) TransferCounters {
	c := TransferCounters{
		Pieces:         t.NumPieces(),
		Downloaded:     st.BytesReadData.Int64(),
		Uploaded:       st.BytesWrittenData.Int64(),
		ConnectedSeeds: st.ConnectedSeeders,
		ConnectedPeers: st.ActivePeers,
		PiecesHave:     st.PiecesComplete,
	}
	if info := t.Info(); info != nil && c.PiecesHave > 0 && info.PieceLength > 0 {
		// BytesCompleted walks missing pieces. Only the short final piece
		// needs a lookup for a contiguous (v1) layout.
		tail := !info.FilesArePieceAligned() && t.Length()%info.PieceLength != 0 && t.PieceBytesMissing(c.Pieces-1) == 0
		c.HeldBytes = heldPieceBytes(c.PiecesHave, info.PieceLength, t.Length(), tail)
	}
	c.Wasted = max(c.Downloaded-st.BytesReadUsefulData.Int64(), 0)
	return c
}

func heldPieceBytes(have int, pieceLength, length int64, shortTailHeld bool) int64 {
	if shortTailHeld {
		return int64(have-1)*pieceLength + length%pieceLength
	}
	return int64(have) * pieceLength
}

// CoversSelection checks whole piece spans, including shared boundary pieces.
// Only the periodic recorder needs this walk, never the live counters.
func (h TorrentHandle) CoversSelection(selections [][]int) bool {
	info := h.t.Info()
	if info == nil || info.PieceLength <= 0 || len(selections) == 0 {
		return false
	}
	_, valid := goalCoverage(info, h.t.PieceStateRuns(), nil)
	for _, files := range selections {
		whole := len(files) > 0
		for _, index := range files {
			if !valid[index] {
				whole = false
				break
			}
		}
		if whole {
			return true
		}
	}
	return false
}

// LoadedTorrent is a torrent the client holds right now.
type LoadedTorrent struct {
	Handle TorrentHandle
	Paused bool
}

// LoadedTorrents returns the loaded torrents by info hash (hex).
func (s *Streamer) LoadedTorrents() map[string]LoadedTorrent {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := make(map[string]LoadedTorrent, len(s.active))
	for h, e := range s.active {
		out[h.HexString()] = LoadedTorrent{Handle: TorrentHandle{e.t}, Paused: e.paused}
	}
	return out
}

// LiveTorrent is what the downloads list shows about a loaded torrent.
type LiveTorrent struct {
	Handle           TorrentHandle
	Counters         TransferCounters
	DownRate, UpRate int64
	Private          bool
}

// Live reads h's LiveTorrent; false when it is not loaded. O(1) per torrent and
// not a "use" of it: see LiveStats.
func (s *Streamer) Live(h metainfo.Hash) (LiveTorrent, bool) {
	s.mu.Lock()
	e, ok := s.active[h]
	if !ok {
		s.mu.Unlock()
		return LiveTorrent{}, false
	}
	l := LiveTorrent{Handle: TorrentHandle{e.t}}
	l.DownRate, l.UpRate = sampleRateLocked(e, time.Now())
	s.mu.Unlock()
	l.Counters = l.Handle.Counters()
	info := l.Handle.t.Info()
	l.Private = info != nil && info.Private != nil && *info.Private
	return l, true
}
