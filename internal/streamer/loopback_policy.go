package streamer

import (
	"github.com/anacrolix/torrent"
	"github.com/anacrolix/torrent/metainfo"
)

// SaveSeedTrackers validates the live tracker policy before persistence. The
// callback may save other settings too, but must not re-enter the tracker gate.
// No publication or tracker edit can pass between validation and installation.
func (s *Streamer) SaveSeedTrackers(trackers []string, save func() error) error {
	old, err := s.changeSeedTrackers(normalizeSeedTrackers(trackers), save)
	if err != nil {
		return err
	}
	for _, h := range old {
		s.Drop(h)
	}
	return nil
}

func (s *Streamer) changeSeedTrackers(trackers []string, save func() error) ([]metainfo.Hash, error) {
	s.loopbackMu.Lock()
	defer s.loopbackMu.Unlock()
	protected := s.matchingTrackerHashes(trackers)
	for h := range protected {
		if s.servedLocked(h) {
			return nil, ErrLoopbackServed
		}
	}
	if save != nil {
		if err := save(); err != nil {
			return nil, err
		}
	}
	for h := range protected {
		s.rememberProtected(h)
	}
	return s.installSeedTrackers(trackers), nil
}

// RPC can replace trackers before a pending stopped announce runs. Check
// both the live trackers and the hosts the dispatcher might still contact.
func (s *Streamer) matchingTrackerHashes(trackers []string) map[metainfo.Hash]bool {
	if len(trackers) == 0 || s.client == nil {
		return nil
	}
	protected := make(map[metainfo.Hash]bool)
	for _, t := range s.client.Torrents() {
		if matchesSeedTracker(announcesOf(t), trackers) {
			protected[t.InfoHash()] = true
		}
	}
	var fallbackMask uint64
	for host, bit := range fallbackHostBits {
		if seedHostAllowed(host, trackers) {
			fallbackMask |= bit
		}
	}
	for h, history := range s.trackerHistory {
		if history.matches(trackers, fallbackMask) {
			protected[h] = true
		}
	}
	return protected
}

func (s *Streamer) rememberProtected(h metainfo.Hash) {
	if s.protectedHashes == nil {
		s.protectedHashes = make(map[metainfo.Hash]bool)
	}
	s.protectedHashes[h] = true
	delete(s.trackerHistory, h)
}

// A user can designate any public fallback a seed tracker. Re-adding a
// served handle must skip those tiers, while preserving the other fallbacks.
func (s *Streamer) addFallbacks(t *torrent.Torrent) {
	s.loopbackMu.Lock()
	defer s.loopbackMu.Unlock()
	h := t.InfoHash()
	if s.protectedHashes[h] || !s.allowFallbacks(t) {
		return
	}
	if s.servedLocked(h) {
		var safe [][]string
		for _, tier := range publicTrackers {
			if !s.protectedTiers([][]string{tier}) {
				safe = append(safe, tier)
			}
		}
		t.AddTrackers(safe)
		s.rememberTrackerHosts(h, safe)
		return
	}
	t.AddTrackers(publicTrackers)
	s.recordTrackerSet(h, publicTrackers, s.protectedTiers(publicTrackers))
}
