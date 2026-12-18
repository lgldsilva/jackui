package streamer

import (
	"net/url"
	"strings"

	"github.com/anacrolix/torrent/bencode"
)

// Some Amigos Share torrents omit the private flag. Check the actual
// announce host, never the passkey, path or query.
func protectedAnnounces(tiers [][]string) bool {
	for _, tier := range tiers {
		for _, raw := range tier {
			u, err := url.Parse(raw)
			if err != nil {
				continue
			}
			host := strings.TrimSuffix(strings.ToLower(u.Hostname()), ".")
			if host == "amigos-share.club" || strings.HasSuffix(host, ".amigos-share.club") {
				return true
			}
		}
	}
	return false
}

// Older cache entries include the client's fallback list. Preserve other
// original trackers, signed URLs and tiers without changing the cached data.
func withoutFallbacks(tiers [][]string) [][]string {
	fallback := make(map[string]bool)
	for _, tier := range publicTrackers {
		for _, raw := range tier {
			fallback[raw] = true
		}
	}
	var result [][]string
	for _, tier := range tiers {
		var keep []string
		for _, raw := range tier {
			if !fallback[raw] {
				keep = append(keep, raw)
			}
		}
		if len(keep) > 0 {
			result = append(result, keep)
		}
	}
	return result
}

func privateInfoBytes(raw []byte) bool {
	var flags struct {
		Private bool `bencode:"private"`
	}
	return len(raw) > 0 && bencode.Unmarshal(raw, &flags) == nil && flags.Private
}
