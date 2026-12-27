package streamer

import (
	"net/url"
	"strings"
	"unique"

	"github.com/anacrolix/torrent/metainfo"
)

// The engine dispatches stopped events by short hash, even after a drop.
// Retain host membership for this client, never tracker paths or queries.
// The common fallback list takes one word per hash. Custom host strings are
// interned and identical hosts are recorded just once per hash.
type trackerHistory struct {
	fallbacks uint64
	other     map[unique.Handle[string]]bool
}

func trackerHostname(raw string) string {
	u, err := url.Parse(raw)
	if err != nil {
		return ""
	}
	return strings.TrimSuffix(strings.ToLower(u.Hostname()), ".")
}

var fallbackHostBits = func() map[string]uint64 {
	bits := make(map[string]uint64)
	for _, tier := range publicTrackers {
		for _, raw := range tier {
			host := trackerHostname(raw)
			if bits[host] == 0 {
				// Entries beyond the word size fall back to the custom host set.
				bits[host] = uint64(1) << len(bits)
			}
		}
	}
	return bits
}()

func (history *trackerHistory) add(host string) {
	if bit := fallbackHostBits[host]; bit != 0 {
		history.fallbacks |= bit
		return
	}
	if history.other == nil {
		history.other = make(map[unique.Handle[string]]bool)
	}
	history.other[unique.Make(host)] = true
}

func (history trackerHistory) matches(trackers []string, fallbackMask uint64) bool {
	if history.fallbacks&fallbackMask != 0 {
		return true
	}
	for host := range history.other {
		if seedHostAllowed(host.Value(), trackers) {
			return true
		}
	}
	return false
}

func (s *Streamer) rememberTrackerHosts(h metainfo.Hash, tiers [][]string) {
	if s.protectedHashes[h] || len(tiers) == 0 {
		return
	}
	history := s.trackerHistory[h]
	for _, tier := range tiers {
		for _, raw := range tier {
			if host := trackerHostname(raw); host != "" {
				history.add(host)
			}
		}
	}
	if s.trackerHistory == nil {
		s.trackerHistory = make(map[metainfo.Hash]trackerHistory)
	}
	s.trackerHistory[h] = history
}

// A successful attach can race a drop before the client lookup. MergeSpec
// can also return a piece-layer error after merging trackers into a handle.
func (s *Streamer) recordAttachments(hashes []metainfo.Hash, tiers [][]string, protected bool, err error) {
	for _, h := range hashes {
		t, ok := s.client.Torrent(h)
		if err != nil && (!ok || (protected && !s.protectedHandle(t))) {
			continue
		}
		s.recordTrackerSet(h, tiers, protected)
		if ok && t.InfoHash() != h {
			s.recordTrackerSet(t.InfoHash(), tiers, protected)
		}
	}
}

func (s *Streamer) recordTrackerSet(h metainfo.Hash, tiers [][]string, protected bool) {
	if protected {
		s.rememberProtected(h)
		return
	}
	s.rememberTrackerHosts(h, tiers)
}
