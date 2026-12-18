package streamer

import (
	"encoding/json"
	"strings"
	"testing"
)

func TestScrapeDisplay(t *testing.T) {
	info := TorrentInfo{Trackers: []string{"https://user:secret@tracker.example:443/secret?secret", "https://tracker.example:443/other", "invalid"}}
	data, err := json.Marshal(info)
	if err != nil || strings.Contains(string(data), "secret") || strings.Count(string(data), "tracker.example") != 1 || len(info.Trackers) != 3 {
		t.Fatal(string(data), err)
	}
	for addr, want := range map[string]string{"bad": "", "192.0.2.45:6881": "192.0.2.0/24", "[2001:db8:2:3::1]:1": "2001:db8:2::/48"} {
		if got := peerNetwork(addr); got != want {
			t.Errorf("prefix %q, want %q", got, want)
		}
	}
}
