package middleware

import (
	"bytes"
	"fmt"
	"log"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/gin-gonic/gin"
)

const relayHeader = "X-Test-Relayed"

type webReq struct {
	method, host, path, peer string
	headers                  map[string]string
}

func serveWeb(t *testing.T, p WebProtection, rq webReq) *httptest.ResponseRecorder {
	t.Helper()
	gin.SetMode(gin.TestMode)
	r := gin.New()
	r.Use(p.Handlers()...)
	r.Any("/api/*path", func(c *gin.Context) { c.String(http.StatusOK, "ok") })
	return rq.serve(r)
}

func (rq webReq) serve(h http.Handler) *httptest.ResponseRecorder {
	if rq.method == "" {
		rq.method = http.MethodPost
	}
	if rq.path == "" {
		rq.path = "/api/x"
	}
	req := httptest.NewRequest(rq.method, rq.path, nil)
	if rq.host != "" {
		req.Host = rq.host
	}
	if rq.peer != "" {
		req.RemoteAddr = rq.peer
	}
	for k, v := range rq.headers {
		req.Header.Set(k, v)
	}
	w := httptest.NewRecorder()
	h.ServeHTTP(w, req)
	return w
}

func captureLog(t *testing.T) *bytes.Buffer {
	t.Helper()
	var buf bytes.Buffer
	prev := log.Writer()
	log.SetOutput(&buf)
	t.Cleanup(func() { log.SetOutput(prev) })
	return &buf
}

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
		{"sibling subdomain", "https://other.app.test", "app.test", 403},
		{"suffix trick", "https://app.test.evil.test", "app.test", 403},
		{"userinfo trick", "https://app.test@evil.test", "app.test", 403},
		{"null", "null", "app.test", 403},
		{"file", "file://", "app.test", 403},
		{"custom scheme is not the web host", "app://app.test", "app.test", 403},
		{"garbage", "https://%zz", "app.test", 403},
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

func TestForwardedHostNeedsATrustedProxy(t *testing.T) {
	cases := []struct {
		name    string
		proxies []string
		peer    string
		want    int
	}{
		{"none trusted", nil, "10.0.0.9:1", 403},
		{"by address", []string{"10.0.0.9"}, "10.0.0.9:1", 200},
		{"by cidr", []string{"192.168.0.0/16", "10.0.0.0/8"}, "10.0.0.9:1", 200},
		{"ipv4-mapped peer", []string{"10.0.0.0/8"}, "[::ffff:10.0.0.9]:1", 200},
		{"another peer", []string{"10.0.0.9"}, "10.0.0.8:1", 403},
		{"an invalid entry voids the list", []string{"10.0.0.9", "nope"}, "10.0.0.9:1", 403},
		{"peer without address", []string{"10.0.0.9"}, "@", 403},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			w := serveWeb(t, WebProtection{TrustedProxies: tc.proxies}, webReq{host: "backend:8989", peer: tc.peer,
				headers: map[string]string{"Origin": "https://app.test", "X-Forwarded-Host": "app.test, inner.test"}})
			if w.Code != tc.want {
				t.Fatalf("status = %d, want %d", w.Code, tc.want)
			}
		})
	}
	// A trusted proxy that sends no X-Forwarded-Host leaves Host in charge.
	w := serveWeb(t, WebProtection{TrustedProxies: []string{"10.0.0.9"}},
		webReq{host: "app.test", peer: "10.0.0.9:1", headers: map[string]string{"Origin": "https://app.test"}})
	if w.Code != 200 {
		t.Fatalf("no X-Forwarded-Host = %d, want 200", w.Code)
	}
	// An inner hop may announce its own name while Host stays public.
	w = serveWeb(t, WebProtection{TrustedProxies: []string{"10.0.0.9"}}, webReq{host: "app.test", peer: "10.0.0.9:1",
		headers: map[string]string{"Origin": "https://app.test", "X-Forwarded-Host": "inner.test"}})
	if w.Code != 200 {
		t.Fatalf("public Host with an inner X-Forwarded-Host = %d, want 200", w.Code)
	}
}

func TestUnknownHostsAreOnlyReported(t *testing.T) {
	captured := captureLog(t)
	gin.SetMode(gin.TestMode)
	p := WebProtection{BaseURL: "https://app.test", AllowedHosts: []string{"NAS.lan", "https://url.test:8443", "[fd00::1]"}, TrustedProxies: []string{"10.0.0.9"}}
	r := gin.New()
	r.Use(p.Handlers()...)
	r.Any("/api/*path", func(c *gin.Context) { c.Status(http.StatusOK) })
	get := func(host string, headers map[string]string) {
		t.Helper()
		w := webReq{method: http.MethodGet, host: host, peer: "10.0.0.9:1", headers: headers}.serve(r)
		if w.Code != http.StatusOK {
			t.Fatalf("host %q = %d, want 200", host, w.Code)
		}
	}
	for _, h := range []string{"app.test", "app.test:8989", "nas.LAN:8989", "url.test", "[FD00::1]:8989", "localhost:8989", "127.0.0.1", "[::1]:1"} {
		get(h, nil)
	}
	get("backend:8989", map[string]string{"X-Forwarded-Host": "app.test"})
	if captured.Len() != 0 {
		t.Fatalf("expected hosts reported: %s", captured)
	}

	get("rebound.test:1", nil)
	get("REBOUND.test:2", nil)
	if n := strings.Count(captured.String(), "rebound.test"); n != 1 {
		t.Fatalf("unknown host logged %d times, want once: %s", n, captured)
	}

	captured.Reset()
	get("forged\nINFO fake entry "+strings.Repeat("x", 5000), nil)
	if out := captured.String(); strings.Count(out, "\n") != 1 || len(out) > 400 {
		t.Fatalf("host not sanitized or truncated: %d bytes %q", len(out), out)
	}

	captured.Reset()
	for i := range 5 * maxLoggedValues {
		get(fmt.Sprintf("h%d.test", i), nil)
	}
	if n := strings.Count(captured.String(), "\n"); n >= maxLoggedValues {
		t.Fatalf("%d hosts reported, want fewer than %d", n, maxLoggedValues)
	}
}

func TestEmptyAllowedHostsIsOff(t *testing.T) {
	captured := captureLog(t)
	serveWeb(t, WebProtection{BaseURL: "https://app.test"}, webReq{method: http.MethodGet, host: "any.test"})
	if captured.Len() != 0 {
		t.Fatalf("no list configured, yet: %s", captured)
	}
}

func TestOnceLogIsBounded(t *testing.T) {
	captureLog(t)
	var o onceLog
	for i := range 10 * maxLoggedValues {
		o.printf("%q", fmt.Sprint(i))
	}
	if len(o.seen) != maxLoggedValues {
		t.Fatalf("holds %d values, want %d", len(o.seen), maxLoggedValues)
	}
}

func TestFramePolicy(t *testing.T) {
	captureLog(t)
	cases := []struct {
		name         string
		ancestors    []string
		csp, options string
	}{
		{"default", nil, "frame-ancestors 'self'", "SAMEORIGIN"},
		{"off", []string{"OFF"}, "", ""},
		{"extra origins", []string{"https://dash.test/", "https://*.lan.test:8443"}, "frame-ancestors 'self' https://dash.test https://*.lan.test:8443", ""},
		{"unusable entries keep the default", []string{"*", "https://a.test;script-src", "dash.test"}, "frame-ancestors 'self'", "SAMEORIGIN"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			h := serveWeb(t, WebProtection{FrameAncestors: tc.ancestors}, webReq{method: http.MethodGet}).Header()
			if h.Get("Content-Security-Policy") != tc.csp || h.Get("X-Frame-Options") != tc.options {
				t.Fatalf("CSP %q XFO %q, want %q %q", h.Get("Content-Security-Policy"), h.Get("X-Frame-Options"), tc.csp, tc.options)
			}
			if h.Get("X-Content-Type-Options") != "nosniff" || h.Get("Referrer-Policy") != "strict-origin-when-cross-origin" {
				t.Fatalf("missing headers: %v", h)
			}
		})
	}
}
