package streamer

import (
	"net"
	"testing"
	"time"

	"github.com/anacrolix/dht/v2"
	"github.com/anacrolix/torrent"
	"github.com/anacrolix/torrent/metainfo"
)

func TestInboundPeersCountsOnlyOutsiders(t *testing.T) {
	public := &net.TCPAddr{IP: net.IPv4(8, 8, 8, 8), Port: 1}
	for name, tc := range map[string]struct {
		source  torrent.PeerSource
		network string
		addr    net.Addr
		want    bool
	}{
		"public tcp":     {torrent.PeerSourceIncoming, "tcp", public, true},
		"we dialed":      {torrent.PeerSourceTracker, "tcp", public, false},
		"utp":            {torrent.PeerSourceIncoming, "udp", public, false},
		"private":        {torrent.PeerSourceIncoming, "tcp", &net.TCPAddr{IP: net.IPv4(192, 168, 0, 2), Port: 1}, false},
		"loopback":       {torrent.PeerSourceIncoming, "tcp", &net.TCPAddr{IP: net.IPv6loopback, Port: 1}, false},
		"not an address": {torrent.PeerSourceIncoming, "tcp", &net.UnixAddr{Name: "x"}, false},
		"no address":     {torrent.PeerSourceIncoming, "tcp", nil, false},
	} {
		s := &Streamer{inbound: &inboundPeers{}}
		pc := &torrent.PeerConn{Discovery: tc.source, Network: tc.network}
		if tc.addr != nil {
			pc.RemoteAddr = tc.addr
		}
		s.inbound.note(pc, metainfo.Hash{})
		if got := time.Since(s.LastInboundPeer()) < time.Minute; got != tc.want {
			t.Errorf("%s: counted = %v, want %v", name, got, tc.want)
		}
	}
}

func TestNodeNetworkWithoutEngine(t *testing.T) {
	s := &Streamer{}
	if n, ok := s.DHTNodes(); ok || n != 0 {
		t.Errorf("dht = %d %v, want unknown", n, ok)
	}
	if down, up := s.SessionTotals(); down != 0 || up != 0 {
		t.Errorf("totals = %d %d", down, up)
	}
	if !s.LastInboundPeer().IsZero() {
		t.Error("no peer came in")
	}
}

// dhtClient is a loopback engine whose DHT never contacts the public nodes.
func dhtClient(t *testing.T) *torrent.Client {
	t.Helper()
	cfg := torrent.NewDefaultClientConfig()
	cfg.DataDir = t.TempDir()
	cfg.SetListenAddr("127.0.0.1:0")
	cfg.DhtStartingNodes = func(string) dht.StartingNodesGetter { return func() ([]dht.Addr, error) { return nil, nil } }
	cfg.DisableTrackers, cfg.NoDefaultPortForwarding, cfg.DisableIPv6 = true, true, true
	client, err := torrent.NewClient(cfg)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { client.Close() })
	return client
}

func TestDHTNodes(t *testing.T) {
	offline, err := NewOfflineForTesting(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { offline.client.Close() })
	if n, ok := offline.DHTNodes(); ok {
		t.Errorf("dht off = %d, want unknown", n)
	}
	s, other := &Streamer{client: dhtClient(t)}, dhtClient(t)
	if n, ok := s.DHTNodes(); !ok || n != 0 {
		t.Errorf("empty table = %d %v, want a known zero", n, ok)
	}
	s.client.DhtServers()[0].Ping(other.DhtServers()[0].Addr().(*net.UDPAddr))
	deadline := time.Now().Add(5 * time.Second)
	for n, _ := s.DHTNodes(); n != 1; n, _ = s.DHTNodes() {
		if time.Now().After(deadline) {
			t.Fatalf("nodes = %d after one answered", n)
		}
		time.Sleep(10 * time.Millisecond)
	}
	if down, up := s.SessionTotals(); down != 0 || up != 0 {
		t.Errorf("totals = %d %d before any transfer", down, up)
	}
}
