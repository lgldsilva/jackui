package middleware

import (
	"bytes"
	"fmt"
	"log"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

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

func TestUnusableConfigurationIsReported(t *testing.T) {
	cases := []struct {
		name string
		p    WebProtection
		want string
	}{
		{"base url without scheme", WebProtection{BaseURL: "app.test"}, "JACKUI_BASE_URL"},
		{"wildcard origin", WebProtection{AllowedOrigins: []string{"https://*.app.test"}}, `JACKUI_ALLOWED_ORIGINS: ignoring "https://*.app.test"`},
		{"any-host ancestor", WebProtection{FrameAncestors: []string{"https://*:8443"}}, `JACKUI_FRAME_ANCESTORS: ignoring "https://*:8443"`},
		{"usable", WebProtection{BaseURL: "https://app.test", AllowedOrigins: []string{"https://b.test"}, FrameAncestors: []string{"https://*.b.test"}}, ""},
		{"unset", WebProtection{}, ""},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			captured := captureLog(t)
			tc.p.Handlers()
			if out := captured.String(); !strings.Contains(out, tc.want) || (tc.want == "") != (out == "") {
				t.Fatalf("log = %q, want %q", out, tc.want)
			}
		})
	}
}

func TestUnknownHostsAreOnlyReported(t *testing.T) {
	captured := captureLog(t)
	gin.SetMode(gin.TestMode)
	p := WebProtection{BaseURL: "https://app.test", AllowedHosts: []string{"NAS.lan", "https://url.test:8443", "[fd00::1]"}}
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
	if captured.Len() != 0 {
		t.Fatalf("expected hosts reported: %s", captured)
	}
	get("backend:8989", map[string]string{"X-Forwarded-Host": "app.test"})
	if !strings.Contains(captured.String(), "backend") {
		t.Fatalf("only the Host header counts here: %q", captured)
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
	if n := strings.Count(captured.String(), "\n"); n > maxLoggedValues {
		t.Fatalf("%d lines logged, want at most %d", n, maxLoggedValues)
	}
}

func TestEmptyAllowedHostsIsOff(t *testing.T) {
	captured := captureLog(t)
	serveWeb(t, WebProtection{BaseURL: "https://app.test"}, webReq{method: http.MethodGet, host: "any.test"})
	if captured.Len() != 0 {
		t.Fatalf("no list configured, yet: %s", captured)
	}
}

// Without a base URL an empty Host is as unknown as any other.
func TestEmptyHostIsNotExpected(t *testing.T) {
	for _, base := range []string{"", "https://app.test"} {
		if expectedHosts(WebProtection{BaseURL: base, AllowedHosts: []string{"nas.lan"}})[""] {
			t.Errorf("base %q: the empty host must not be expected", base)
		}
	}
}

func TestOnceLogIsBoundedAndRecovers(t *testing.T) {
	captured := captureLog(t)
	now := time.Unix(1_700_000_000, 0)
	o := onceLog{now: func() time.Time { return now }}
	for i := range 10 * maxLoggedValues {
		o.warn("report", fmt.Sprintf("v%d", i), "note")
	}
	if len(o.seen) != maxLoggedValues || strings.Count(captured.String(), "report") != maxLoggedValues {
		t.Fatalf("holds %d values, logged %s", len(o.seen), captured)
	}
	if n := strings.Count(captured.String(), "suppressed"); n != 1 {
		t.Fatalf("suppression announced %d times, want once", n)
	}

	captured.Reset()
	now = now.Add(onceLogReset - time.Second)
	o.warn("report", "https://owner.test", "note")
	if captured.Len() != 0 {
		t.Fatalf("reset too early: %s", captured)
	}
	now = now.Add(time.Second)
	o.warn("report", "https://owner.test", "note")
	if !strings.Contains(captured.String(), "owner.test") || len(o.seen) != 1 {
		t.Fatalf("a flood must not hide later values: %q (%d held)", captured, len(o.seen))
	}

	// A set that never filled keeps its promise of one line per value.
	captured.Reset()
	now = now.Add(10 * onceLogReset)
	o.warn("report", "https://owner.test", "note")
	if captured.Len() != 0 {
		t.Fatalf("value repeated: %s", captured)
	}
}

func TestOnceLogConcurrentUse(t *testing.T) {
	captureLog(t)
	var o onceLog
	var wg sync.WaitGroup
	for g := range 8 {
		wg.Go(func() {
			for i := range 200 {
				o.warn("report", fmt.Sprint(g, i%50), "note")
			}
		})
	}
	wg.Wait()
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
		{"unusable entries keep the default", []string{"*", "https://*", "https://a.test;script-src", "dash.test"}, "frame-ancestors 'self'", "SAMEORIGIN"},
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

func TestOnceLogQuotesTheValue(t *testing.T) {
	captured := captureLog(t)
	(&onceLog{}).warn("report", "evil\nWARNING: forged\r", "note")
	if got := captured.String(); strings.Count(got, "\n") != 1 || !strings.Contains(got, `"evil\nWARNING: forged\r"`) {
		t.Errorf("log = %q, want one line with the value quoted", got)
	}
}
