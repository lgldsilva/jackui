package netguard

import (
	"context"
	"errors"
	"net"
	"testing"
	"time"
)

// #350: tracker announces from the (main) torrent client go through these
// guards, so a tracker host vetted as public cannot be rebound to a private
// address at dial time — and a UDP announce cannot be sent to one either.
// An exact trusted host:port (JACKUI_TRUSTED_FETCH_ADDRS) is the operator's
// explicit exemption for a LAN tracker.

func TestTrackerDialRefusesNonPublicUnlessTrusted(t *testing.T) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	go func() {
		for {
			conn, err := ln.Accept()
			if err != nil {
				return
			}
			conn.Close()
		}
	}()
	addr := ln.Addr().String() // loopback: blocked for server-side fetches

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if _, err := TrackerDialContext(nil)(ctx, "tcp", addr); err == nil {
		t.Fatal("guarded tracker dial reached a loopback address without a trust entry")
	}
	conn, err := TrackerDialContext([]string{addr})(ctx, "tcp", addr)
	if err != nil {
		t.Fatalf("trusted tracker dial failed: %v", err)
	}
	conn.Close()
}

func TestTrackerPacketRefusesNonPublicUnlessTrusted(t *testing.T) {
	pc, err := TrackerListenPacket(nil)("udp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer pc.Close()
	private := &net.UDPAddr{IP: net.ParseIP("10.0.0.1"), Port: 6969}
	if _, err := pc.WriteTo([]byte("announce"), private); !errors.Is(err, ErrTrackerRefused) {
		t.Fatalf("WriteTo private tracker err=%v, want ErrTrackerRefused", err)
	}

	trustedPC, err := TrackerListenPacket([]string{"127.0.0.1:6969"})("udp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer trustedPC.Close()
	loopback := &net.UDPAddr{IP: net.ParseIP("127.0.0.1"), Port: 6969}
	if _, err := trustedPC.WriteTo([]byte("announce"), loopback); err != nil {
		t.Fatalf("WriteTo trusted tracker err=%v, want nil", err)
	}
	// Trust is exact-match: a different port on the same host stays refused.
	other := &net.UDPAddr{IP: net.ParseIP("127.0.0.1"), Port: 6970}
	if _, err := trustedPC.WriteTo([]byte("announce"), other); !errors.Is(err, ErrTrackerRefused) {
		t.Fatalf("WriteTo untrusted port err=%v, want ErrTrackerRefused", err)
	}
}
