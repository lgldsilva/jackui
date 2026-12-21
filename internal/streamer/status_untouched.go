package streamer

import "github.com/anacrolix/torrent/metainfo"

// StatusUntouched reports the torrent's user-facing status — the same labels
// ActiveList shows (paused, fetching-metadata, downloading, seeding,
// complete) — WITHOUT refreshing lastAccess: a monitoring read (the file
// manager listing) that must not count as "use" and pin the torrent against
// the idle reaper the way a player poll does.
func (s *Streamer) StatusUntouched(hash metainfo.Hash) (string, bool) {
	s.mu.Lock()
	e, ok := s.active[hash]
	if !ok {
		s.mu.Unlock()
		return "", false
	}
	status := statusForLocked(e)
	s.mu.Unlock()
	return status, true
}
