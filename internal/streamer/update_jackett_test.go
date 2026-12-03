package streamer

import "testing"

// A config change to an unusable Jackett URL must stop trusting the previous
// address: otherwise the old host stays reachable through the SSRF guard and
// keeps getting the (new) apikey injected into its .torrent links.
func TestUpdateJackett_InvalidURLClearsTrustedAddr(t *testing.T) {
	s := NewForTesting()
	s.UpdateJackett("http://old-jackett.lan:9117", "OLD")
	if addr, _ := s.jackett(); addr != "old-jackett.lan:9117" {
		t.Fatalf("setup: addr = %q", addr)
	}

	s.UpdateJackett("not a url ::", "NEW")

	if addr, _ := s.jackett(); addr != "" {
		t.Fatalf("addr after invalid URL = %q, want empty (fail closed)", addr)
	}
	if got := s.TrustedFetchAddrs(); len(got) != 0 {
		t.Fatalf("TrustedFetchAddrs = %q, want none", got)
	}
}
