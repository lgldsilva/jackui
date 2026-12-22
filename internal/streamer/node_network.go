package streamer

import (
	"net"
	"strings"
	"sync/atomic"
	"time"

	"github.com/anacrolix/dht/v2"
	"github.com/anacrolix/torrent"
	"github.com/anacrolix/torrent/metainfo"

	"github.com/lgldsilva/jackui/internal/netguard"
)

// inboundPeers remembers when a peer last connected from outside: the only
// proof this node has that its port is open.
type inboundPeers struct{ last atomic.Int64 }

// note is the engine's handshake callback. Only TCP counts: a uTP peer may come
// in through the mapping our own packets opened, and private addresses are this
// host's own clients.
func (p *inboundPeers) note(pc *torrent.PeerConn, _ metainfo.Hash) {
	if pc.Discovery != torrent.PeerSourceIncoming || !strings.HasPrefix(pc.Network, "tcp") || pc.RemoteAddr == nil {
		return
	}
	host, _, err := net.SplitHostPort(pc.RemoteAddr.String())
	if err != nil || netguard.IsBlockedIP(net.ParseIP(host)) {
		return
	}
	p.last.Store(time.Now().UnixNano())
}

// LastInboundPeer is when a public address last opened a connection to the peer
// port; zero when none did.
func (s *Streamer) LastInboundPeer() time.Time {
	if s.inbound == nil || s.inbound.last.Load() == 0 {
		return time.Time{}
	}
	return time.Unix(0, s.inbound.last.Load())
}

// DHTNodes counts the responsive nodes of every routing table (IPv4 and IPv6);
// false when the DHT is off.
func (s *Streamer) DHTNodes() (n int, ok bool) {
	if s.client == nil {
		return 0, false
	}
	for _, srv := range s.client.DhtServers() {
		if st, is := srv.Stats().(dht.ServerStats); is {
			n, ok = n+st.GoodNodes, true
		}
	}
	return n, ok
}

// SessionTotals is the payload moved by every torrent since the engine started.
func (s *Streamer) SessionTotals() (down, up int64) {
	if s.client == nil {
		return 0, 0
	}
	st := s.client.ConnStats()
	return st.BytesReadData.Int64(), st.BytesWrittenData.Int64()
}
