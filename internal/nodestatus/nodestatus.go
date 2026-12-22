// Package nodestatus answers "how is this node doing" for the transfers footer
// and the metrics scrape: free download disk, DHT nodes and whether peers can
// reach the BitTorrent port. Every answer comes from memory within a short
// bound, and what is not known is reported as unknown, never as zero.
package nodestatus

import (
	"context"
	"sync"
	"time"

	"github.com/lgldsilva/jackui/internal/diskutil"
	"github.com/lgldsilva/jackui/internal/gluetun"
)

// PortState tells whether peers can open connections to this node.
type PortState string

const (
	PortReachable   PortState = "reachable"
	PortUnreachable PortState = "unreachable"
	PortUnknown     PortState = "unknown"
)

// PortStates is every PortState, for the metrics' fixed label set.
var PortStates = []PortState{PortReachable, PortUnreachable, PortUnknown}

const (
	diskTTL = 15 * time.Second
	dhtTTL  = 5 * time.Second
	vpnTTL  = 30 * time.Second
	// inboundProof is how long one peer connecting from outside keeps the port
	// known as reachable.
	inboundProof = time.Hour
)

// Engine is what the torrent engine knows about its own network.
type Engine interface {
	// DHTNodes is false when the DHT is off.
	DHTNodes() (int, bool)
	ListenPort() int
	// LastInboundPeer is the last connection a public address opened to the
	// peer port; zero when there was none.
	LastInboundPeer() time.Time
}

// Status is one snapshot; a nil figure is unknown.
type Status struct {
	FreeBytes *int64    `json:"freeBytes"`
	DHTNodes  *int64    `json:"dhtNodes"`
	Port      PortState `json:"port"`
}

// Probe holds the readings of one node. Safe for concurrent use.
type Probe struct {
	engine         Engine
	disk, dht, vpn *reading // vpn is nil without a VPN control server
}

// New watches the disk holding dir and, when vpnControl is set, the port the VPN
// forwards. Nothing is read before the first Status.
func New(engine Engine, dir, vpnControl string) *Probe {
	p := &Probe{
		engine: engine,
		disk: &reading{ttl: diskTTL, load: func() (int64, bool) {
			if dir == "" {
				return 0, false
			}
			return diskutil.BoundedUsage(dir)
		}},
		// The DHT server answers under its own lock, which its network I/O shares.
		dht: &reading{ttl: dhtTTL, load: func() (int64, bool) {
			n, ok := engine.DHTNodes()
			return int64(n), ok
		}},
	}
	if vpnControl != "" {
		p.vpn = &reading{ttl: vpnTTL, load: func() (int64, bool) { return forwardedPort(vpnControl) }}
	}
	return p
}

func forwardedPort(control string) (int64, bool) {
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	port, err := gluetun.ForwardedPort(ctx, control)
	return int64(port), err == nil
}

// Status reads everything at once, so a slow source delays the answer by
// maxWait at most, however many of them are slow.
func (p *Probe) Status() Status {
	var s Status
	var wg sync.WaitGroup
	wg.Go(func() { s.FreeBytes = known(p.disk.get()) })
	wg.Go(func() { s.DHTNodes = known(p.dht.get()) })
	wg.Go(func() { s.Port = p.port() })
	wg.Wait()
	return s
}

// port trusts only evidence: the VPN forwarding another port means nobody gets
// in, a peer that came in means others can. A matching port alone proves
// nothing, so it stays unknown.
func (p *Probe) port() PortState {
	if p.vpn != nil {
		if forwarded, ok := p.vpn.get(); ok && forwarded != int64(p.engine.ListenPort()) {
			return PortUnreachable
		}
	}
	if last := p.engine.LastInboundPeer(); !last.IsZero() && time.Since(last) < inboundProof {
		return PortReachable
	}
	return PortUnknown
}

func known(v int64, ok bool) *int64 {
	if !ok {
		return nil
	}
	return &v
}
