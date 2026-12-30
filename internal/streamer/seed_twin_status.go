package streamer

import (
	"os"

	"github.com/anacrolix/torrent/metainfo"
)

// ReplacementStatus exposes fixed codes for this owner's current upload only.
// A file saved since the last reconciliation has no verdict yet.
func (s *Streamer) ReplacementStatus(old metainfo.Hash, owner int64) string {
	path := s.replacementPath(old, owner)
	st, err := os.Stat(path)
	if err != nil {
		return ""
	}
	r := replacement{owner: owner, path: path, saved: st.ModTime().UnixNano()}
	s.twinMu.Lock()
	status, tw := s.twinStatus[r], s.twins[old]
	s.twinMu.Unlock()
	if status == "" {
		return "saved"
	}
	if s.seedPaused(old) {
		return "paused"
	}
	if status != "seeding" {
		return status
	}
	if tw == nil || tw.from != r || isClosed(tw.t) {
		return "waiting"
	}
	if s.TrackerRefused(old, owner) {
		return "refused"
	}
	return "seeding"
}

func (s *Streamer) seedPaused(old metainfo.Hash) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	e := s.active[old]
	return e != nil && e.paused
}

// Called asynchronously, outside storage callbacks. A delayed error from a
// previous opening must never take down its successor.
func (s *Streamer) suspendTwin(old metainfo.Hash, tw *seedTwin) {
	s.twinMu.Lock()
	defer s.twinMu.Unlock()
	if s.twins[old] != tw {
		return
	}
	s.closeTwinLocked(old)
	if s.twinStatus == nil {
		s.twinStatus = map[replacement]string{}
	}
	s.twinStatus[tw.from] = "unavailable"
}

func (s *Streamer) finishTwins(keep map[metainfo.Hash]replacement, status map[replacement]string) {
	s.twinMu.Lock()
	defer s.twinMu.Unlock()
	// A read can fail between checking a running twin and publishing this pass.
	for old, r := range keep {
		if s.twins[old] == nil && s.twinStatus[r] == "unavailable" {
			status[r] = "unavailable"
		}
	}
	s.twinStatus = status
	for old := range s.twins {
		if _, ok := keep[old]; !ok {
			s.closeTwinLocked(old)
		}
	}
}
