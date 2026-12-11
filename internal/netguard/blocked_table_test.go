package netguard

import (
	"net"
	"testing"
)

// TestIsBlockedIP_Table pins every non-public range IsBlockedIP must refuse,
// at both edges where the range has a public neighbour, in plain, 16-byte and
// IPv4-mapped forms (#321).
func TestIsBlockedIP_Table(t *testing.T) {
	cases := []struct {
		name string
		ip   string
		want bool
	}{
		// CGNAT 100.64.0.0/10
		{"cgnat first", "100.64.0.0", true},
		{"cgnat last", "100.127.255.255", true},
		{"cgnat mapped", "::ffff:100.64.0.1", true},
		{"below cgnat", "100.63.255.255", false},
		{"above cgnat", "100.128.0.0", false},
		// IPv4 multicast 224.0.0.0/4
		{"v4 multicast first", "224.0.0.0", true},
		{"v4 multicast ssdp", "239.255.255.250", true},
		{"v4 multicast mapped", "::ffff:224.0.0.251", true},
		{"below v4 multicast", "223.255.255.255", false},
		// IPv6 multicast ff00::/8, every scope
		{"v6 multicast node", "ff01::1", true},
		{"v6 multicast link", "ff02::1", true},
		{"v6 multicast site", "ff05::1:3", true},
		{"v6 multicast org", "ff08::1", true},
		{"v6 multicast global", "ff0e::1", true},
		{"site-local top edge", "feff::1", true}, // fec0::/10 (deprecated) ends here
		// NAT64 64:ff9b::/96 (well-known) and 64:ff9b:1::/48 (local-use)
		{"nat64 private", "64:ff9b::a00:1", true},
		{"nat64 public", "64:ff9b::808:808", true},
		{"nat64 last", "64:ff9b::ffff:ffff", true},
		{"nat64 local-use", "64:ff9b:1::1", true},
		{"after nat64 wkp", "64:ff9b::1:0:0", false},
		// 6to4 2002::/16 and its relay anycast 192.88.99.0/24
		{"6to4 private", "2002:a00:1::1", true},
		{"6to4 last", "2002:ffff:ffff::1", true},
		{"6to4 relay anycast", "192.88.99.1", true},
		{"below 6to4", "2001:ffff::1", false},
		{"above 6to4", "2003::1", false},
		// Teredo 2001::/32
		{"teredo", "2001:0:4136:e378::1", true},
		// IPv4-compatible ::/96 and IPv4-translated ::ffff:0:0:0/96
		{"v4-compatible", "::a00:1", true},
		{"v4-translated private", "::ffff:0:a00:1", true},
		{"v4-translated public", "::ffff:0:808:808", true},
		// Discard-only 100::/64
		{"discard-only", "100::1", true},
		// Fail closed on anything that is not an IP.
		{"nil", "", true},
		// Public controls
		{"google dns", "8.8.8.8", false},
		{"cloudflare v6", "2606:4700:4700::1111", false},
		{"google v6", "2001:4860:4860::8888", false},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			if got := IsBlockedIP(net.ParseIP(c.ip)); got != c.want {
				t.Errorf("IsBlockedIP(%q) = %v, want %v", c.ip, got, c.want)
			}
		})
	}
}

// A truncated or oversized slice is not an address: refuse it rather than
// dialling whatever the resolver handed back.
func TestIsBlockedIP_MalformedFailsClosed(t *testing.T) {
	for _, ip := range []net.IP{nil, {}, {1, 2, 3}, make(net.IP, 17)} {
		if !IsBlockedIP(ip) {
			t.Errorf("IsBlockedIP(%v) = false, want true (fail closed)", []byte(ip))
		}
	}
}
