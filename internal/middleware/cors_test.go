package middleware

import (
	"net/http"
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
		{"cast receiver without auth", http.MethodGet, castReceiverOrigin, "/api/media/1", false, "*"},
		{"cast receiver outside media", http.MethodGet, castReceiverOrigin, "/api/x", true, ""},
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
	// The media grant must not let a page add the headers other checks trust.
	w := serveWeb(t, corsPolicy(true), webReq{method: http.MethodOptions, path: "/api/media/1?token=t",
		headers: map[string]string{"Origin": "https://receiver.test", "Access-Control-Request-Method": "GET"}})
	allowed := strings.ToLower(w.Header().Get("Access-Control-Allow-Headers"))
	if !strings.Contains(allowed, "range") || strings.Contains(allowed, "x-jackui") || strings.Contains(allowed, "authorization") {
		t.Fatalf("media Access-Control-Allow-Headers = %q", allowed)
	}
}
