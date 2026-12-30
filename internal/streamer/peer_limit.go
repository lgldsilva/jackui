package streamer

import (
	"fmt"

	"github.com/anacrolix/torrent/metainfo"
)

// MaxPeerLimit is the highest per-torrent connection limit SetPeerLimit applies.
const MaxPeerLimit = 1<<16 - 1

// SetPeerLimit changes the connection limit of a loaded torrent. Pause is
// modelled as a limit of 0, so a paused torrent only records the new one, for
// Resume: applying it would start the torrent again.
func (s *Streamer) SetPeerLimit(hash metainfo.Hash, limit int) error {
	if limit < 1 {
		return fmt.Errorf("invalid peer limit %d", limit)
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	e, ok := s.active[hash]
	if !ok {
		return ErrTorrentNotActive
	}
	e.peerLimit = min(limit, MaxPeerLimit)
	if !e.paused {
		e.setConns(e.peerLimit)
	}
	return nil
}

// PeerLimit is the connection limit the torrent runs with, or resumes with: its
// own or, when none was set or it is not loaded, the configured one.
func (s *Streamer) PeerLimit(hash metainfo.Hash) int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.connsForLocked(s.active[hash])
}

// connsForLocked: caller holds s.mu; e may be nil.
func (s *Streamer) connsForLocked(e *entry) int {
	if e != nil && e.peerLimit > 0 {
		return e.peerLimit
	}
	return s.cfg.establishedConns()
}

func (e *entry) setConns(n int) {
	e.t.SetMaxEstablishedConns(n)
	if e.twin != nil {
		e.twin.SetMaxEstablishedConns(n)
	}
}
