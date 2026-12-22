package main

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/gin-gonic/gin"

	"github.com/lgldsilva/jackui/internal/config"
)

const (
	foreignOrigin = "https://evil.example"
	publicHost    = "jackui.example.test"
	castOrigin    = "https://www.gstatic.com"
)

// probe is one browser/native request against the full production router.
type probe struct {
	method, host, path, body string
	headers                  map[string]string
}

func (p probe) serve(h http.Handler) *httptest.ResponseRecorder {
	req := httptest.NewRequest(p.method, p.path, strings.NewReader(p.body))
	if p.host != "" {
		req.Host = p.host
	}
	for k, v := range p.headers {
		req.Header.Set(k, v)
	}
	w := httptest.NewRecorder()
	h.ServeHTTP(w, req)
	return w
}

// A page on another site must not change state on a node without auth, where
// nothing but the network position authorizes the request.
func TestForeignPageCannotChangeState(t *testing.T) {
	gin.SetMode(gin.TestMode)
	r := setupRouter(routerDeps(t, config.NodeConfig{}))
	hit := 0
	for _, m := range []string{http.MethodPost, http.MethodPut, http.MethodPatch, http.MethodDelete} {
		r.Handle(m, "/__test/mutate", func(c *gin.Context) { hit++; c.Status(http.StatusOK) })
	}
	for _, m := range []string{http.MethodPost, http.MethodPut, http.MethodPatch, http.MethodDelete} {
		w := probe{method: m, path: "/__test/mutate", headers: map[string]string{"Origin": foreignOrigin}}.serve(r)
		if w.Code != http.StatusForbidden {
			t.Errorf("%s from %s = %d, want 403", m, foreignOrigin, w.Code)
		}
	}
	if hit != 0 {
		t.Fatalf("handler ran %d times for a foreign origin", hit)
	}
	if w := (probe{method: http.MethodPost, path: "/__test/mutate"}).serve(r); w.Code != http.StatusOK || hit != 1 {
		t.Fatalf("request without Origin = %d (hits %d), want 200", w.Code, hit)
	}
}

func TestForeignPageCannotReadTheAPI(t *testing.T) {
	gin.SetMode(gin.TestMode)
	r := setupRouter(routerDeps(t, config.NodeConfig{}))
	// Auth is off here, so a ?token= proves nothing and must not open media.
	for _, path := range []string{"/api/stream/active", "/api/stream/active?token=x", "/status", "/api/auth/config"} {
		w := probe{method: http.MethodGet, path: path, headers: map[string]string{"Origin": foreignOrigin}}.serve(r)
		if got := w.Header().Get("Access-Control-Allow-Origin"); got != "" {
			t.Errorf("GET %s: ACAO = %q, want none", path, got)
		}
		if w.Code != http.StatusOK {
			t.Errorf("GET %s = %d: an unlisted origin loses CORS, not the response", path, w.Code)
		}
	}
}

func TestResponsesCarryBrowserGuards(t *testing.T) {
	gin.SetMode(gin.TestMode)
	r := setupRouter(routerDeps(t, config.NodeConfig{}))
	for _, path := range []string{"/healthz", "/api/auth/config", "/api/no-such-route"} {
		h := probe{method: http.MethodGet, path: path}.serve(r).Header()
		for name, want := range map[string]string{
			"X-Frame-Options": "SAMEORIGIN", "Content-Security-Policy": "frame-ancestors 'self'",
			"X-Content-Type-Options": "nosniff", "Referrer-Policy": "strict-origin-when-cross-origin",
		} {
			if got := h.Get(name); got != want {
				t.Errorf("%s: %s = %q, want %q", path, name, got, want)
			}
		}
	}
}
