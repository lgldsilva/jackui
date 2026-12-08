package publicationstream

import (
	"context"
	"net"
	"testing"
)

// The tracker connections are checked at dial/send time, so a tracker host
// that resolves to a public address when vetted and to a private one when
// announced (DNS rebinding) is still never contacted.
func TestTrackerGuardRefusesPrivateDestinations(t *testing.T) {
	pc, err := guardedListenPacket("udp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer pc.Close()
	for _, dst := range []net.Addr{
		&net.UDPAddr{IP: net.ParseIP("127.0.0.1"), Port: 6969},
		&net.UDPAddr{IP: net.ParseIP("192.168.0.100"), Port: 6969},
		&net.IPAddr{IP: net.ParseIP("93.184.216.34")},
	} {
		if _, err := pc.WriteTo([]byte("x"), dst); err == nil {
			t.Fatalf("UDP tracker packet sent to %v", dst)
		}
	}
	if _, err := guardedTrackerDial(context.Background(), "tcp", "127.0.0.1:80"); err == nil {
		t.Fatal("HTTP tracker dial to loopback was allowed")
	}
}

func TestSwarmClientConfigGuardsTrackers(t *testing.T) {
	sw := DefaultSwarmConfig()
	s := &Source{cfg: Config{Swarm: &sw}}
	cfg := s.clientConfig()
	if cfg.TrackerDialContext == nil || cfg.TrackerListenPacket == nil {
		t.Fatal("swarm mode must guard tracker connections")
	}
}
