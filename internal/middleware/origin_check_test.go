package middleware

import (
	"net/http"
	"strings"
	"testing"

	"github.com/gin-gonic/gin"
)

func TestOriginCheckComparesWithHost(t *testing.T) {
	cases := []struct {
		name, origin, host string
		want               int
	}{
		{"no origin", "", "app.test", 200},
		{"same origin", "http://app.test:8989", "app.test:8989", 200},
		{"tls ends at the proxy", "https://app.test", "app.test", 200},
		{"letter case", "HTTPS://App.Test", "aPP.tEST", 200},
		{"default port in host", "https://app.test", "app.test:443", 200},
		{"default port in origin", "http://app.test:80", "app.test", 200},
		{"trailing dot", "https://app.test.", "app.test", 200},
		{"ipv4", "http://192.168.1.5:8989", "192.168.1.5:8989", 200},
		{"ipv6", "http://[::1]:8989", "[::1]:8989", 200},
		{"ipv6 spelling", "http://[fd00:0:0::1]", "[FD00::1]", 200},
		{"ipv6 other port", "http://[::1]:8989", "[::1]:9999", 403},
		{"other host", "https://evil.test", "app.test", 403},
		{"other port", "http://app.test:9000", "app.test:8989", 403},
		{"other port, explicit default in host", "http://app.test:9000", "app.test:80", 403},
		{"proxy strips the port from host", "http://nas.lan:8080", "nas.lan", 200},
		{"proxy strips the port, ipv6", "http://[fd00::1]:8080", "[fd00::1]", 200},
		{"proxy strips the port, other name", "http://evil.test:8080", "nas.lan", 403},
		{"sibling subdomain", "https://other.app.test", "app.test", 403},
		{"suffix trick", "https://app.test.evil.test", "app.test", 403},
		{"userinfo trick", "https://app.test@evil.test", "app.test", 403},
		{"null", "null", "app.test", 403},
		{"file", "file://", "app.test", 403},
		{"custom scheme is not the web host", "app://app.test", "app.test", 403},
		{"garbage", "https://%zz", "app.test", 403},
		{"empty name", "http://.", "app.test", 403},
		{"empty name with port", "http://.:9", "app.test", 403},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			w := serveWeb(t, WebProtection{}, webReq{host: tc.host, headers: map[string]string{"Origin": tc.origin}})
			if w.Code != tc.want {
				t.Fatalf("Origin %q on Host %q = %d, want %d", tc.origin, tc.host, w.Code, tc.want)
			}
		})
	}
}

func TestOriginCheckBrowserVerdict(t *testing.T) {
	p := WebProtection{BaseURL: "https://app.test/ui/"}
	cases := []struct {
		name, site, origin string
		want               int
	}{
		{"same-origin behind a Host-rewriting proxy", "same-origin", "https://unlisted.test", 200},
		{"same-origin with an opaque origin", "same-origin", "null", 200},
		{"started by the user", "none", "chrome-extension://abc", 200},
		{"cross-site wins over a matching host", "cross-site", "http://backend:8989", 403},
		{"unknown verdict wins over a matching host", "future-value", "http://backend:8989", 403},
		{"same-site sibling", "same-site", "https://other.app.test", 403},
		{"listed origin", "cross-site", "https://app.test", 200},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			w := serveWeb(t, p, webReq{host: "backend:8989", headers: map[string]string{"Origin": tc.origin, "Sec-Fetch-Site": tc.site}})
			if w.Code != tc.want {
				t.Fatalf("status = %d, want %d", w.Code, tc.want)
			}
		})
	}
}

func TestOriginCheckAllowlistAndSwitches(t *testing.T) {
	post := func(origin string) webReq {
		return webReq{host: "backend:8989", headers: map[string]string{"Origin": origin}}
	}
	list := WebProtection{BaseURL: "https://app.test", AllowedOrigins: []string{"app://jackui", "https://tv.test:8443/"}}
	for origin, want := range map[string]int{
		"https://app.test": 200, "app://jackui": 200, "https://tv.test:8443": 200,
		"http://app.test": 403, "https://tv.test": 403, "app://other": 403,
	} {
		if w := serveWeb(t, list, post(origin)); w.Code != want {
			t.Errorf("%s = %d, want %d", origin, w.Code, want)
		}
	}
	// Neither spelling may open the server to every page.
	captured := captureLog(t)
	for _, wide := range []string{"*", "null"} {
		p := WebProtection{AllowedOrigins: []string{wide}}
		for _, origin := range []string{"https://evil.test", "null"} {
			if w := serveWeb(t, p, post(origin)); w.Code != 403 {
				t.Errorf("allowlist %q let %s through", wide, origin)
			}
		}
	}
	if !strings.Contains(captured.String(), `JACKUI_ALLOWED_ORIGINS: ignoring "*"`) {
		t.Errorf("an unusable entry must be reported: %s", captured)
	}
	if w := serveWeb(t, WebProtection{OriginCheckOff: true}, post("https://evil.test")); w.Code != 200 {
		t.Errorf("switched off = %d, want 200", w.Code)
	}
	relayed := post("https://edge.test")
	relayed.headers[relayHeader] = "1"
	if w := serveWeb(t, WebProtection{RelayHeader: relayHeader}, relayed); w.Code != 200 {
		t.Errorf("relayed by the edge = %d, want 200", w.Code)
	}
	if w := serveWeb(t, WebProtection{}, relayed); w.Code != 403 {
		t.Errorf("no relay header configured = %d, want 403", w.Code)
	}
}

func TestOriginCheckRefusal(t *testing.T) {
	captured := captureLog(t)
	gin.SetMode(gin.TestMode)
	r := gin.New()
	r.Use(WebProtection{}.Handlers()...)
	hits := 0
	r.Any("/api/*path", func(c *gin.Context) { hits++; c.Status(http.StatusOK) })
	evil := map[string]string{"Origin": "https://evil.test"}
	for range 3 {
		w := webReq{host: "app.test", headers: evil}.serve(r)
		if w.Code != http.StatusForbidden || !strings.Contains(w.Body.String(), ErrOriginRefused) {
			t.Fatalf("refusal = %d %s", w.Code, w.Body)
		}
	}
	if hits != 0 {
		t.Fatalf("handler ran %d times after a refusal", hits)
	}
	if n := strings.Count(captured.String(), "evil.test"); n != 1 {
		t.Errorf("refusals logged %d times, want once: %s", n, captured)
	}
	for _, m := range []string{http.MethodGet, http.MethodHead} {
		if w := (webReq{method: m, host: "app.test", headers: evil}).serve(r); w.Code != http.StatusOK {
			t.Errorf("%s = %d: reads are not refused", m, w.Code)
		}
	}
}

// X-Forwarded-Host counts from any peer: a page cannot add it (see
// TestPreflightNeverGrantsTheHeadersTheCheckTrusts).
func TestForwardedHostNamesTheSite(t *testing.T) {
	cases := []struct {
		name, host, forwarded, origin string
		want                          int
	}{
		{"proxy rewrites host", "backend:8989", "app.test", "https://app.test", 200},
		{"first of a chain", "backend:8989", "app.test, inner.test", "https://app.test", 200},
		{"inner hop, public host", "app.test", "inner.test", "https://app.test", 200},
		{"port stripped", "backend:8989", "nas.lan", "http://nas.lan:8080", 200},
		{"port kept", "backend:8989", "nas.lan:8080", "http://nas.lan:9000", 403},
		{"names another site", "backend:8989", "app.test", "https://evil.test", 403},
		{"absent", "backend:8989", "", "https://app.test", 403},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			w := serveWeb(t, WebProtection{}, webReq{host: tc.host, headers: map[string]string{"Origin": tc.origin, "X-Forwarded-Host": tc.forwarded}})
			if w.Code != tc.want {
				t.Fatalf("status = %d, want %d", w.Code, tc.want)
			}
		})
	}
}

// Browsers mark the request even when something on the way dropped Origin.
func TestMissingOriginStillHonoursTheBrowserVerdict(t *testing.T) {
	captured := captureLog(t)
	p := WebProtection{RelayHeader: relayHeader}
	for site, want := range map[string]int{"": 200, "same-origin": 200, "none": 200, "same-site": 403, "cross-site": 403, "unknown": 403} {
		if w := serveWeb(t, p, webReq{headers: map[string]string{"Sec-Fetch-Site": site}}); w.Code != want {
			t.Errorf("Sec-Fetch-Site %q without Origin = %d, want %d", site, w.Code, want)
		}
	}
	if !strings.Contains(captured.String(), "no Origin, Sec-Fetch-Site cross-site") {
		t.Errorf("refusal not explained: %s", captured)
	}
	// The edge drops Origin but relays Sec-Fetch-Site; it has already decided.
	if w := serveWeb(t, p, webReq{headers: map[string]string{"Sec-Fetch-Site": "cross-site", relayHeader: "1"}}); w.Code != 200 {
		t.Errorf("relayed = %d, want 200", w.Code)
	}
}
