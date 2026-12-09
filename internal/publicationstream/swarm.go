package publicationstream

import (
	"fmt"
	"net"
	"net/netip"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/anacrolix/torrent"
	"github.com/anacrolix/torrent/iplist"
	"github.com/anacrolix/torrent/metainfo"
	"golang.org/x/time/rate"

	"github.com/lgldsilva/jackui/internal/netguard"
)

// defaultSwarmStallTimeout bounds how long a swarm-mode read waits for data
// when SwarmConfig.StallTimeout is zero: discovery (trackers, DHT, PEX) can
// take minutes to find a peer that holds the next piece.
const defaultSwarmStallTimeout = 10 * time.Minute

// SwarmConfig turns a Source from loopback mode (only the static Peers, no
// discovery) into swarm mode: pieces come from the torrent's real swarm,
// still through the bounded cache. A nil *SwarmConfig is loopback mode.
type SwarmConfig struct {
	// ListenPort is the TCP port accepted peers connect to, on every IPv4
	// interface. Zero picks an ephemeral port. Every Source runs its own
	// client, so the Stager treats a fixed port as the base of an allocated
	// range (publicationbridge.allocator) instead of colliding every Source
	// on the one port; a bare second New with the same port still fails.
	ListenPort int
	// Trackers are announce URLs (http, https or udp), the only ones the
	// Source announces to. Every tracker connection is checked when made:
	// one on a loopback/private address is refused, configured or not.
	Trackers []string
	// UseDHT enables the mainline DHT (a private torrent never uses it).
	UseDHT bool
	// BlockPrivatePeers refuses peers on non-public addresses (loopback,
	// RFC1918, CGNAT, link-local, ULA, unspecified, multicast and the other
	// ranges netguard.IsBlockedIP refuses), except the static Peers' IPs.
	// The zero value is false: production callers start from
	// DefaultSwarmConfig, which sets it.
	BlockPrivatePeers bool
	// UploadRateLimit is the upload cap in bytes/s. Zero uploads nothing,
	// like loopback mode.
	UploadRateLimit int
	// StallTimeout is how long a read may go without data, across stalls,
	// before it fails with ErrStalled. Zero means 10 minutes.
	StallTimeout time.Duration
}

// DefaultSwarmConfig is the production starting point: DHT on, private
// peers blocked, no upload, the default stall timeout.
func DefaultSwarmConfig() SwarmConfig {
	return SwarmConfig{UseDHT: true, BlockPrivatePeers: true, StallTimeout: defaultSwarmStallTimeout}
}

// normalizeSwarm validates c and returns a defaulted copy the caller can no
// longer mutate. nil stays nil (loopback mode).
func normalizeSwarm(c *SwarmConfig) (*SwarmConfig, error) {
	if c == nil {
		return nil, nil
	}
	if c.ListenPort < 0 || c.ListenPort > 65535 || c.UploadRateLimit < 0 || c.StallTimeout < 0 {
		return nil, fmt.Errorf("%w: swarm listen port, upload rate limit and stall timeout must be in range", ErrAdmission)
	}
	out := *c
	out.Trackers = nil
	seen := map[string]bool{}
	for _, raw := range c.Trackers {
		tr := strings.TrimSpace(raw)
		if tr == "" || seen[tr] {
			continue
		}
		if err := ValidTracker(tr); err != nil {
			return nil, err
		}
		seen[tr] = true
		out.Trackers = append(out.Trackers, tr)
	}
	if out.StallTimeout == 0 {
		out.StallTimeout = defaultSwarmStallTimeout
	}
	return &out, nil
}

// ValidTracker reports whether tr is an announce URL swarm mode accepts:
// http, https or udp with a host. A caller merging trackers from elsewhere
// (a metainfo) filters with it, so one odd URL does not refuse the Source.
func ValidTracker(tr string) error {
	u, err := url.Parse(tr)
	if err != nil || u.Host == "" {
		return fmt.Errorf("%w: tracker %q is not an announce URL", ErrAdmission, tr)
	}
	switch u.Scheme {
	case "http", "https", "udp":
		return nil
	}
	return fmt.Errorf("%w: tracker %q: scheme %q is not http, https or udp", ErrAdmission, tr, u.Scheme)
}

// clientConfig is the torrent client configuration of the Source's mode.
// Both modes download only into the bounded storage; loopback mode disables
// every discovery mechanism and listens on loopback, swarm mode enables
// trackers, PEX and (opt-in) the DHT and listens on every IPv4 interface.
// uTP, webseeds, webtorrent, LSD and port forwarding stay off in both.
func (s *Source) clientConfig() *torrent.ClientConfig {
	cfg := torrent.NewDefaultClientConfig()
	cfg.DisableWebseeds = true
	cfg.DisableWebtorrent = true
	cfg.DisableIPv6 = true
	cfg.DisableUTP = true
	cfg.NoDefaultPortForwarding = true
	cfg.LocalServiceDiscovery = nil
	cfg.Seed = false
	cfg.NoUpload = true // publishing and seeding are separate; this node only downloads
	sw := s.cfg.Swarm
	if sw == nil {
		cfg.DisableTrackers = true
		cfg.NoDHT = true
		cfg.DisablePEX = true
		cfg.SetListenAddr("127.0.0.1:0")
		return cfg
	}
	cfg.NoDHT = !sw.UseDHT
	cfg.SetListenAddr(net.JoinHostPort("0.0.0.0", strconv.Itoa(sw.ListenPort)))
	if sw.BlockPrivatePeers {
		cfg.IPBlocklist = newPeerBlocklist(s.peers)
	}
	// Trackers are checked again when contacted, not only when vetted.
	cfg.TrackerDialContext = guardedTrackerDial
	cfg.TrackerListenPacket = guardedListenPacket
	if sw.UploadRateLimit > 0 {
		cfg.NoUpload = false
		cfg.UploadRateLimiter = rate.NewLimiter(rate.Limit(sw.UploadRateLimit), 0)
	}
	return cfg
}

// checkListenAddrs refuses a loopback-mode client listening beyond loopback.
// Swarm mode listens on every interface by design.
func checkListenAddrs(addrs []net.Addr, swarm bool) error {
	if swarm {
		return nil
	}
	for _, a := range addrs {
		if !isLoopbackAddr(a) {
			return fmt.Errorf("%w: torrent client listening on non-loopback %s", ErrAdmission, a)
		}
	}
	return nil
}

// withoutTrackers is mi without its announce list: the client announces
// only to SwarmConfig.Trackers, which the caller vetted (a cached metainfo
// may carry a magnet's tr= URLs, including private addresses or a private
// tracker's passkey). The info, hence the infohash, is unchanged.
func withoutTrackers(mi *metainfo.MetaInfo) *metainfo.MetaInfo {
	out := *mi
	out.Announce, out.AnnounceList = "", nil
	return &out
}

// addSwarmTrackers announces to the configured trackers, the only ones the
// Source uses (withoutTrackers). Loopback mode adds none.
func (s *Source) addSwarmTrackers(t *torrent.Torrent) {
	if s.cfg.Swarm == nil || len(s.cfg.Swarm.Trackers) == 0 {
		return
	}
	tiers := make([][]string, 0, len(s.cfg.Swarm.Trackers))
	for _, tr := range s.cfg.Swarm.Trackers {
		tiers = append(tiers, []string{tr})
	}
	t.AddTrackers(tiers)
}

// ListenAddrs are the addresses the current torrent client accepts peers on.
func (s *Source) ListenAddrs() []net.Addr {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.client == nil {
		return nil
	}
	return s.client.ListenAddrs()
}

// pieceStallTimeout is how long one whole-piece read may wait: the swarm's
// budget in swarm mode (there is no recovery to run in between), the
// loopback StallTimeout otherwise.
func (s *Source) pieceStallTimeout() time.Duration {
	if s.cfg.Swarm != nil {
		return s.cfg.Swarm.StallTimeout
	}
	return s.stallIn
}

// swarmStallDecisionLocked waits for discovery while the read has gone
// without data for less than the swarm StallTimeout. The first stall is
// detected stallIn after the last progress, so the clock starts that far
// back. The caller holds s.mu.
func (s *Source) swarmStallDecisionLocked(peers int) (stallAction, string) {
	now := time.Now()
	if s.stallSince.IsZero() {
		s.stallSince = now.Add(-s.stallIn)
	}
	waited := now.Sub(s.stallSince).Round(time.Millisecond)
	if limit := s.cfg.Swarm.StallTimeout; waited >= limit {
		return stallFail, fmt.Sprintf("no data from the swarm for %s (limit %s, %d peer connection(s))", waited, limit, peers)
	}
	return stallWait, fmt.Sprintf("no data for %s with %d peer connection(s); waiting for swarm peers", waited, peers)
}

// peerBlocklist is the swarm-mode IP blocklist: every address
// netguard.IsBlockedIP refuses for server-side fetches, minus the IPs of
// the static peers the operator configured explicitly.
type peerBlocklist struct {
	exempt map[netip.Addr]bool
}

func newPeerBlocklist(static []torrent.PeerInfo) peerBlocklist {
	b := peerBlocklist{exempt: map[netip.Addr]bool{}}
	for _, p := range static {
		if ta, ok := p.Addr.(*net.TCPAddr); ok {
			if a, ok := netip.AddrFromSlice(ta.IP); ok {
				b.exempt[a.Unmap()] = true
			}
		}
	}
	return b
}

// Lookup implements iplist.Ranger. An address that does not parse is
// blocked.
func (b peerBlocklist) Lookup(ip net.IP) (iplist.Range, bool) {
	a, ok := netip.AddrFromSlice(ip)
	if !ok {
		return iplist.Range{Description: "bad IP"}, true
	}
	if b.exempt[a.Unmap()] || !netguard.IsBlockedIP(ip) {
		return iplist.Range{}, false
	}
	return iplist.Range{First: ip, Last: ip, Description: "non-public peer address"}, true
}

// NumRanges implements iplist.Ranger. The set is predicate-based, so this is
// only a non-zero marker that a blocklist is installed.
func (peerBlocklist) NumRanges() int { return 1 }
