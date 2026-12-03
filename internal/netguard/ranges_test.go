package netguard

import (
	"net"
	"testing"
)

// Non-public ranges beyond loopback/RFC1918/link-local: each one can reach an
// internal or carrier service, or embed one (NAT64/6to4/Teredo), so a
// server-side fetch must not dial it.
func TestIsBlockedIP_NonPublicRanges(t *testing.T) {
	blocked := []string{
		"100.64.0.1", "100.127.255.254", // CGNAT (Tailscale, carrier NAT)
		"0.1.2.3",                      // "this network"
		"192.0.0.8",                    // IETF protocol assignments
		"198.18.0.1", "198.19.255.255", // benchmarking
		"240.0.0.1", "255.255.255.255", // reserved + broadcast
		"224.0.0.251", "239.255.255.250", // multicast
		"64:ff9b::a00:1",       // NAT64 of 10.0.0.1
		"64:ff9b:1::1",         // local-use NAT64
		"2002:a00:1::1",        // 6to4 of 10.0.0.1
		"2001:0:4136:e378::1",  // Teredo
		"fec0::1",              // deprecated site-local
		"ff02::1", "ff05::1:3", // IPv6 multicast
		"::a00:1", // IPv4-compatible
	}
	for _, s := range blocked {
		if !IsBlockedIP(net.ParseIP(s)) {
			t.Errorf("IsBlockedIP(%s) = false, want true", s)
		}
	}
	public := []string{"100.63.255.255", "100.128.0.1", "198.20.0.1", "8.8.8.8", "2606:4700:4700::1111", "2001:4860:4860::8888"}
	for _, s := range public {
		if IsBlockedIP(net.ParseIP(s)) {
			t.Errorf("IsBlockedIP(%s) = true, want false (public)", s)
		}
	}
}
