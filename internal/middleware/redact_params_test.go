package middleware

import (
	"strings"
	"testing"

	"github.com/gin-gonic/gin"
)

// Fetch routes take the upstream URL (with its indexer apikey/passkey) or a
// magnet (whose tr= trackers carry passkeys) as a query value, so the access
// log must mask those values, not only ?token=.
func TestRedactToken_FetchCredentials(t *testing.T) {
	cases := []struct{ in, want string }{
		{"/api/convert/torrent-to-magnet?url=http%3A%2F%2Fjackett%3A9117%2Fdl%2Fx%3Fapikey%3DK",
			"/api/convert/torrent-to-magnet?url=REDACTED"},
		{"/api/stream/health/abc?magnet=magnet%3A%3Fxt%3Durn%3Abtih%3Aabc%26tr%3Dhttp%3A%2F%2Ft%2FPASS%2Fannounce",
			"/api/stream/health/abc?magnet=REDACTED"},
		{"/x?apikey=K&q=a", "/x?apikey=REDACTED&q=a"},
		{"/x?q=a&passkey=P", "/x?q=a&passkey=REDACTED"},
		{"/x?apiKey=K", "/x?apiKey=REDACTED"},
		{"/x?q=matrix&page=2", "/x?q=matrix&page=2"},
		// net/url decodes query names, so an encoded name still reaches the handler.
		{"/api/convert/torrent-to-magnet?%75rl=https%3A%2F%2Fx%2FSECRET", "/api/convert/torrent-to-magnet?%75rl=REDACTED"},
		{"/x?%55%52%4c=https%3A%2F%2Fx%2FSECRET", "/x?%55%52%4c=REDACTED"},
		{"/x?%61pi%6Bey=K", "/x?%61pi%6Bey=REDACTED"},
	}
	for _, c := range cases {
		if got := RedactToken(c.in); got != c.want {
			t.Errorf("RedactToken(%q) = %q, want %q", c.in, got, c.want)
		}
	}
}

func TestRedactingLogFormatter_FetchURL(t *testing.T) {
	line := RedactingLogFormatter(gin.LogFormatterParams{
		Method: "GET",
		Path:   "/api/convert/torrent-to-magnet?url=http%3A%2F%2Fh%2Fdl%3Fapikey%3DSECRET",
	})
	if strings.Contains(line, "SECRET") || strings.Contains(line, "apikey") {
		t.Fatalf("access log leaks the fetch URL: %s", line)
	}
}
