package streamer

import "github.com/anacrolix/torrent"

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
	Wasted int64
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
	c.Wasted = max(c.Downloaded-st.BytesReadUsefulData.Int64(), 0)
	return c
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
