package streamer

import "github.com/anacrolix/torrent/metainfo"

// PinSeed marks a torrent as one that must keep seeding whatever its
// trackers: the idle GC and the viewer-grace drop treat it like a
// seed-tracker torrent. Used for completed downloads the user explicitly
// keeps seeding (downloads.keep_seeding, e.g. a copy published to Drive).
// Idempotent; in memory only — the owner re-pins at boot.
func (s *Streamer) PinSeed(hash metainfo.Hash) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.pinnedSeeds == nil {
		s.pinnedSeeds = make(map[metainfo.Hash]struct{})
	}
	s.pinnedSeeds[hash] = struct{}{}
}

// UnpinSeed undoes PinSeed. Idempotent.
func (s *Streamer) UnpinSeed(hash metainfo.Hash) {
	s.mu.Lock()
	delete(s.pinnedSeeds, hash)
	s.mu.Unlock()
}

// IsSeedPinned reports whether PinSeed holds the torrent.
func (s *Streamer) IsSeedPinned(hash metainfo.Hash) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	_, ok := s.pinnedSeeds[hash]
	return ok
}
