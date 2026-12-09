package netguard

import (
	"context"
	"errors"
	"net"
)

// ErrTrackerRefused: a tracker announce was addressed to a non-public IP
// that is not exactly on the trusted list.
var ErrTrackerRefused = errors.New("tracker on a non-public address refused")

// TrackerDialContext returns the HTTP(S) tracker dialer for a torrent
// client: it resolves and checks the address at dial time (DialContext), so
// a tracker host that was vetted as public when the magnet/metainfo was
// admitted cannot be rebound (DNS rebinding) to a private address when the
// client announces. trusted exempts exact host:port entries (the operator's
// JACKUI_TRUSTED_FETCH_ADDRS list, e.g. a LAN tracker).
func TrackerDialContext(trusted []string) func(ctx context.Context, network, addr string) (net.Conn, error) {
	return func(ctx context.Context, network, addr string) (net.Conn, error) {
		return DialContext(ctx, network, addr, trusted...)
	}
}

// TrackerListenPacket returns the UDP tracker socket factory: each packet's
// destination is checked when it is sent, against the same trusted list.
func TrackerListenPacket(trusted []string) func(network, addr string) (net.PacketConn, error) {
	return func(network, addr string) (net.PacketConn, error) {
		pc, err := net.ListenPacket(network, addr)
		if err != nil {
			return nil, err
		}
		return guardedPacketConn{PacketConn: pc, trusted: trusted}, nil
	}
}

type guardedPacketConn struct {
	net.PacketConn
	trusted []string
}

func (c guardedPacketConn) WriteTo(p []byte, addr net.Addr) (int, error) {
	ua, ok := addr.(*net.UDPAddr)
	if !ok {
		return 0, ErrTrackerRefused
	}
	if IsBlockedIP(ua.IP) && !isTrusted(ua.String(), c.trusted) {
		return 0, ErrTrackerRefused
	}
	return c.PacketConn.WriteTo(p, addr)
}
