package streamer

import (
	"encoding/json"
	"net"
	"net/netip"
	"net/url"
)

// Keep announce credentials for internal use only. API clients receive
// origins, never the passkey, userinfo, path, query or fragment, nor a
// subdomain that may be one (sharedHost).
func (t TorrentInfo) MarshalJSON() ([]byte, error) {
	type wire TorrentInfo
	out := wire(t)
	out.Trackers = TrackerOrigins(t.Trackers)
	return json.Marshal(out)
}

// TrackerOrigins returns the credential-free display form of announce URLs.
func TrackerOrigins(trackers []string) []string {
	var origins []string
	seen := make(map[string]bool)
	for _, raw := range trackers {
		u, err := url.Parse(raw)
		if err != nil || u.Hostname() == "" {
			continue
		}
		switch u.Scheme {
		case "http", "https", "udp", "udp4", "udp6":
			origin := u.Scheme + "://" + sharedHost(u)
			if !seen[origin] {
				origins = append(origins, origin)
				seen[origin] = true
			}
		}
	}
	return origins
}

// PeerNetwork is the address visible to non-administrators.
func PeerNetwork(addr string) string { return peerNetwork(addr) }

func peerNetwork(addr string) string {
	host, _, err := net.SplitHostPort(addr)
	if err != nil {
		return ""
	}
	ip, err := netip.ParseAddr(host)
	if err != nil {
		return ""
	}
	ip = ip.Unmap()
	bits := 48
	if ip.Is4() {
		bits = 24
	}
	return netip.PrefixFrom(ip, bits).Masked().String()
}
