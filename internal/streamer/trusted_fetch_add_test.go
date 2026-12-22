package streamer

import (
	"context"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
)

// An operator-trusted source (JACKUI_TRUSTED_FETCH_ADDRS), with no Jackett
// configured, must be reachable by the torrent-URL add path too — not only by
// /api/convert. Without the entry the same loopback source is refused.
func TestAddFromTorrentURL_HonoursExtraTrustedAddrs(t *testing.T) {
	const hash = "c9a513e47317cd4a8ce2e2f2a2974acbd734ebb3"
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Location", "magnet:?xt=urn:btih:"+hash)
		w.WriteHeader(http.StatusFound)
	}))
	defer srv.Close()
	u, _ := url.Parse(srv.URL)

	untrusted, err := newTestStreamer(t, Config{DataDir: t.TempDir()})
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	defer untrusted.Close()
	if _, _, err := untrusted.addFromTorrentURL(context.Background(), srv.URL+"/dl", nil); err == nil ||
		!strings.Contains(err.Error(), "refusing to fetch") {
		t.Fatalf("untrusted loopback source: err = %v, want the SSRF refusal", err)
	}

	trusted, err := newTestStreamer(t, Config{DataDir: t.TempDir(), TrustedFetchAddrs: []string{u.Host}})
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	defer trusted.Close()
	tor, _, err := trusted.addFromTorrentURL(context.Background(), srv.URL+"/dl", nil)
	if err != nil {
		t.Fatalf("trusted extra source should add: %v", err)
	}
	if got := tor.InfoHash().HexString(); got != hash {
		t.Fatalf("infohash = %s, want %s", got, hash)
	}
}
