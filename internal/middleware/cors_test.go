package middleware

import (
	"net/http"
	"slices"
	"strings"
	"testing"
)

func corsPolicy(tokens bool) WebProtection {
	return WebProtection{
		BaseURL: "https://app.test", AllowedOrigins: []string{"https://listed.test"}, MediaTokens: tokens,
		IsMediaPath: func(p string) bool { return strings.HasPrefix(p, "/api/media/") },
	}
}

func TestCORSGrantsByOriginAndRoute(t *testing.T) {
	cases := []struct {
		name, method, origin, path string
		tokens                     bool
		want                       string
	}{
		{"unlisted", http.MethodGet, "https://evil.test", "/api/x", true, ""},
		{"null", http.MethodGet, "null", "/api/x", true, ""},
		{"listed is echoed", http.MethodGet, "https://listed.test", "/api/x", true, "https://listed.test"},
		{"base url", http.MethodGet, "https://app.test", "/api/x", true, "https://app.test"},
		{"media with token", http.MethodGet, "https://receiver.test", "/api/media/1?token=t", true, "*"},
		{"media HEAD with token", http.MethodHead, "https://receiver.test", "/api/media/1?token=t", true, "*"},
		{"media without token", http.MethodGet, "https://receiver.test", "/api/media/1", true, ""},
		{"token means nothing without auth", http.MethodGet, "https://receiver.test", "/api/media/1?token=t", false, ""},
		{"cast receiver needs the token too", http.MethodGet, "https://www.gstatic.com", "/api/media/1", true, ""},
		{"token outside media", http.MethodGet, "https://receiver.test", "/api/x?token=t", true, ""},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			w := serveWeb(t, corsPolicy(tc.tokens), webReq{method: tc.method, host: "backend:8989", path: tc.path, headers: map[string]string{"Origin": tc.origin}})
			h := w.Header()
			if got := h.Get("Access-Control-Allow-Origin"); got != tc.want || w.Code != http.StatusOK {
				t.Fatalf("status %d ACAO %q, want 200 %q", w.Code, got, tc.want)
			}
			if h.Get("Access-Control-Allow-Credentials") != "" {
				t.Fatal("credentials must never be allowed")
			}
			if !strings.Contains(strings.Join(h.Values("Vary"), ","), "Origin") {
				t.Fatalf("Vary = %v, want Origin", h.Values("Vary"))
			}
		})
	}
}

func TestCORSPreflight(t *testing.T) {
	cases := []struct {
		name, origin, path, method string
		want                       int
	}{
		{"unlisted", "https://evil.test", "/api/x", "POST", 403},
		{"listed", "https://listed.test", "/api/x", "PATCH", 204},
		{"media read", "https://receiver.test", "/api/media/1?token=t", "GET", 204},
		{"media token does not open mutations", "https://receiver.test", "/api/media/1?token=t", "DELETE", 403},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			w := serveWeb(t, corsPolicy(true), webReq{method: http.MethodOptions, host: "app.test", path: tc.path,
				headers: map[string]string{"Origin": tc.origin, "Access-Control-Request-Method": tc.method}})
			if w.Code != tc.want {
				t.Fatalf("status = %d, want %d", w.Code, tc.want)
			}
			if granted := w.Header().Get("Access-Control-Allow-Origin") != ""; granted != (tc.want == 204) {
				t.Fatalf("ACAO = %q on %d", w.Header().Get("Access-Control-Allow-Origin"), w.Code)
			}
		})
	}
}

// The origin check believes X-Forwarded-Host and the relay header because no
// preflight ever lets a page add them, whichever grant the page gets.
func TestPreflightNeverGrantsTheHeadersTheCheckTrusts(t *testing.T) {
	for _, rq := range []struct{ name, origin, path, method, wantHeader string }{
		{"listed", "https://listed.test", "/api/x", "POST", "x-transmission-session-id"},
		{"media", "https://receiver.test", "/api/media/1?token=t", "GET", "range"},
		{"unlisted", "https://evil.test", "/api/x", "POST", ""},
	} {
		t.Run(rq.name, func(t *testing.T) {
			w := serveWeb(t, corsPolicy(true), webReq{method: http.MethodOptions, host: "backend:8989", path: rq.path, headers: map[string]string{
				"Origin": rq.origin, "Access-Control-Request-Method": rq.method,
				"Access-Control-Request-Headers": "x-forwarded-host,x-jackui-edge-forwarded"}})
			allowed := strings.Split(strings.ToLower(w.Header().Get("Access-Control-Allow-Headers")), ",")
			for _, h := range []string{"*", "x-forwarded-host", "x-jackui-edge-forwarded"} {
				if slices.Contains(allowed, h) {
					t.Errorf("preflight grants %q: %v", h, allowed)
				}
			}
			if !slices.Contains(allowed, rq.wantHeader) {
				t.Errorf("Access-Control-Allow-Headers = %v, want %q", allowed, rq.wantHeader)
			}
			if rq.name == "media" && (slices.Contains(allowed, "authorization") || slices.Contains(allowed, "x-jackui-*")) {
				t.Errorf("media grant is too wide: %v", allowed)
			}
		})
	}
}
