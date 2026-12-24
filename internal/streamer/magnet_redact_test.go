package streamer

import (
	"strings"
	"testing"
)

// An indexer that does not escape the title breaks the magnet; the parse error
// quotes it whole, with the private tracker's passkey.
const brokenMagnet = "magnet:?xt=urn:btih:aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa&tr=https://t.example/PASSKEY/announce&x=Show #100% real"

func TestBrokenMagnet_ErrorHidesThePasskey(t *testing.T) {
	s, err := NewOfflineForTesting(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(s.Close)
	_, addErr := s.addMagnet(brokenMagnet, nil)
	_, _, parseErr := s.ParseMagnet(brokenMagnet)
	for name, err := range map[string]error{"add": addErr, "parse": parseErr} {
		if err == nil || strings.Contains(err.Error(), "PASSKEY") || !strings.Contains(err.Error(), "invalid URL escape") {
			t.Errorf("%s error = %v, want the reason without the magnet", name, err)
		}
	}
}
