package streamer

import (
	"context"
	"strings"
	"testing"
)

// An indexer that does not escape the title breaks the magnet; the parse error
// quotes it whole, with the private tracker's passkey.
const (
	brokenMagnet = "magnet:?xt=urn:btih:aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa&tr=https://t.example/PASSKEY/announce&x=Show #100% real"
	// Its "&" escaped once too often: the tracker reads as part of the hash.
	gluedMagnet = "magnet:?xt=urn:btih:aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa%26tr=https://t.example/PASSKEY/announce"
)

func TestBrokenMagnet_ErrorHidesThePasskey(t *testing.T) {
	s, err := NewOfflineForTesting(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(s.Close)
	for magnet, reason := range map[string]string{brokenMagnet: "invalid URL escape", gluedMagnet: "unhandled xt parameter encoding"} {
		_, addErr := s.addMagnet(magnet, nil)
		_, _, parseErr := s.ParseMagnet(magnet)
		for name, err := range map[string]error{"add": addErr, "parse": parseErr} {
			if err == nil || strings.Contains(err.Error(), "PASSKEY") || !strings.Contains(err.Error(), reason) {
				t.Errorf("%s error = %v, want %q without the magnet", name, err, reason)
			}
		}
	}
}

func TestFetchTorrentURL_BadAddressHidesThePasskey(t *testing.T) {
	_, err := NewForTesting().fetchTorrentURL(context.Background(), "http://u:PASSKEY/x.torrent")
	if err == nil || strings.Contains(err.Error(), "PASSKEY") {
		t.Errorf("error = %v, want one without the passkey", err)
	}
}
