package publicationstream

import (
	"context"
	"errors"
	"net"

	"github.com/lgldsilva/jackui/internal/netguard"
)

var errPrivateTracker = errors.New("publicationstream: tracker on a non-public address refused")

// guardedTrackerDial is the swarm client's HTTP(S) tracker dialer: it
// resolves and checks the address at dial time (netguard.DialContext), so a
// tracker host vetted as public cannot be rebound to a private address.
func guardedTrackerDial(ctx context.Context, network, addr string) (net.Conn, error) {
	return netguard.DialContext(ctx, network, addr)
}

// guardedListenPacket is the swarm client's UDP tracker socket: each packet's
// destination is checked when it is sent.
func guardedListenPacket(network, addr string) (net.PacketConn, error) {
	pc, err := net.ListenPacket(network, addr)
	if err != nil {
		return nil, err
	}
	return guardedPacketConn{pc}, nil
}

type guardedPacketConn struct{ net.PacketConn }

func (c guardedPacketConn) WriteTo(p []byte, addr net.Addr) (int, error) {
	ua, ok := addr.(*net.UDPAddr)
	if !ok || netguard.IsBlockedIP(ua.IP) {
		return 0, errPrivateTracker
	}
	return c.PacketConn.WriteTo(p, addr)
}
