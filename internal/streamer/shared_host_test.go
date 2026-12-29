package streamer

import (
	"encoding/json"
	"net/url"
	"strings"
	"testing"
)

// The active torrents are listed to every account: a subdomain that names one
// of them must not be there, in a tracker of any kind.
func TestTorrentInfoJSONHidesASubdomainThatIsAnIdentity(t *testing.T) {
	const secret = "0123456789abcdef"
	data, err := json.Marshal(TorrentInfo{Trackers: []string{
		"https://" + secret + ".tracker.example/announce", "udp://a." + secret + ".tracker.org:80/announce",
		"https://" + secret + ".duckdns.org/announce", publicTrackers[0][0],
	}})
	if err != nil || strings.Contains(string(data), secret) {
		t.Fatal(string(data), err)
	}
	if !strings.Contains(string(data), "udp://tracker.opentrackr.org:1337") {
		t.Errorf("a well-known tracker lost its name: %s", data)
	}
}

func TestSharedHost(t *testing.T) {
	for raw, want := range map[string]string{
		"udp://TRACKER.opentrackr.org.:1337/a": "tracker.opentrackr.org:1337",
		"https://key.t.example.com:443/a":      "example.com:443",
		"https://key.t.example.co.uk/a":        "example.co.uk",
		"https://key.duckdns.org/a":            "duckdns.org",
		"https://key.a.github.io/a":            "github.io",
		"https://key.tracker.lan/a":            "tracker.lan",
		"https://example.com/a":                "example.com",
		"https://co.uk/a":                      "co.uk",
		"http://jackett:9117/a":                "jackett:9117",
		"udp://192.0.2.7:80/a":                 "192.0.2.7:80",
		"udp://[2001:db8::1]:80/a":             "[2001:db8::1]:80",
		"http://[2001:db8::1]/a":               "[2001:db8::1]",
	} {
		u, err := url.Parse(raw)
		if err != nil {
			t.Fatal(err)
		}
		if got := sharedHost(u); got != want {
			t.Errorf("sharedHost(%s) = %q, want %q", raw, got, want)
		}
	}
}
