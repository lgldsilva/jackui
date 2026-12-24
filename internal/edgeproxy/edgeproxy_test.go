package edgeproxy

import (
	"bytes"
	"io"
	"log"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/gin-gonic/gin"
)

var testModTime = time.Unix(1_700_000_000, 0)

func newRouter(t *testing.T, primary string) *gin.Engine {
	t.Helper()
	gin.SetMode(gin.TestMode)
	h, err := New(primary)
	if err != nil {
		t.Fatal(err)
	}
	r := gin.New()
	r.Any("/api/downloads/*path", h)
	r.GET("/api/local-only", func(c *gin.Context) { c.String(http.StatusOK, "edge") })
	return r
}

func TestNewRejectsBadURL(t *testing.T) {
	for _, u := range []string{"", "10.0.0.1:8989", "ftp://x", "http://"} {
		if _, err := New(u); err == nil {
			t.Errorf("New(%q) accepted an invalid primary URL", u)
		}
	}
}

func TestForwardsMethodPathQueryBodyAndAuth(t *testing.T) {
	var got struct {
		method, path, query, body, auth, cookie, incognito, marker, origin string
	}
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		got.method, got.path, got.query, got.body = r.Method, r.URL.Path, r.URL.RawQuery, string(b)
		got.auth, got.cookie = r.Header.Get("Authorization"), r.Header.Get("Cookie")
		got.incognito, got.marker = r.Header.Get("X-JackUI-Incognito"), r.Header.Get(HeaderForwardedBy)
		got.origin = r.Header.Get("Origin")
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusCreated)
		_, _ = w.Write([]byte(`{"id":7}`))
	}))
	defer upstream.Close()

	req := httptest.NewRequest(http.MethodPost, "/api/downloads/batch?x=1&token=abc", strings.NewReader(`{"files":[1]}`))
	req.Header.Set("Authorization", "Bearer jwt")
	req.Header.Set("Cookie", "a=b")
	req.Header.Set("X-JackUI-Incognito", "1")
	req.Header.Set("Origin", "https://edge.example")
	w := httptest.NewRecorder()
	newRouter(t, upstream.URL).ServeHTTP(w, req)

	if w.Code != http.StatusCreated || w.Body.String() != `{"id":7}` {
		t.Fatalf("response = %d %q", w.Code, w.Body.String())
	}
	if got.method != http.MethodPost || got.path != "/api/downloads/batch" || got.query != "x=1&token=abc" {
		t.Fatalf("upstream saw %s %s ?%s", got.method, got.path, got.query)
	}
	if got.body != `{"files":[1]}` || got.auth != "Bearer jwt" || got.cookie != "a=b" || got.incognito != "1" {
		t.Fatalf("upstream lost body/headers: %+v", got)
	}
	if got.marker != "1" {
		t.Fatal("forwarded marker header missing")
	}
	if got.origin != "" {
		t.Fatalf("Origin %q reached the primary; the edge answers for the browser", got.origin)
	}
}

func TestRangeRequestsPassThrough(t *testing.T) {
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.ServeContent(w, r, "f.bin", testModTime, strings.NewReader("0123456789"))
	}))
	defer upstream.Close()
	req := httptest.NewRequest(http.MethodGet, "/api/downloads/file", nil)
	req.Header.Set("Range", "bytes=2-4")
	w := httptest.NewRecorder()
	newRouter(t, upstream.URL).ServeHTTP(w, req)
	if w.Code != http.StatusPartialContent || w.Body.String() != "234" {
		t.Fatalf("range response = %d %q", w.Code, w.Body.String())
	}
}

func TestPrimaryDownReturns502JSON(t *testing.T) {
	upstream := httptest.NewServer(http.NotFoundHandler())
	url := upstream.URL
	upstream.Close() // nothing listening any more
	w := httptest.NewRecorder()
	newRouter(t, url).ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/api/downloads/x", nil))
	if w.Code != http.StatusBadGateway || !strings.Contains(w.Body.String(), "primary unavailable") {
		t.Fatalf("got %d %q", w.Code, w.Body.String())
	}
}

func TestLoopIsRejected(t *testing.T) {
	called := false
	upstream := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) { called = true }))
	defer upstream.Close()
	req := httptest.NewRequest(http.MethodGet, "/api/downloads/x", nil)
	req.Header.Set(HeaderForwardedBy, "1")
	w := httptest.NewRecorder()
	newRouter(t, upstream.URL).ServeHTTP(w, req)
	if w.Code != http.StatusLoopDetected || called {
		t.Fatalf("loop not rejected: code=%d upstream called=%v", w.Code, called)
	}
}

func TestUnproxiedRouteStaysLocal(t *testing.T) {
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		t.Error("local route must not reach the primary")
	}))
	defer upstream.Close()
	w := httptest.NewRecorder()
	newRouter(t, upstream.URL).ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/api/local-only", nil))
	if w.Body.String() != "edge" {
		t.Fatalf("got %q", w.Body.String())
	}
}

// The 502 log line must not let a crafted path forge extra log entries.
func TestPrimaryDownLogIsSanitized(t *testing.T) {
	var buf bytes.Buffer
	prev := log.Writer()
	log.SetOutput(&buf)
	t.Cleanup(func() { log.SetOutput(prev) })

	upstream := httptest.NewServer(http.NotFoundHandler())
	url := upstream.URL
	upstream.Close()
	w := httptest.NewRecorder()
	newRouter(t, url).ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/api/downloads/x%0Aforged-entry", nil))
	if strings.Count(buf.String(), "\n") != 1 || !strings.Contains(buf.String(), "forged-entry") {
		t.Fatalf("log line not sanitized: %q", buf.String())
	}
}

// The edge serves the browser, so its framing policy is the one that counts;
// a sandbox belongs to the content and must survive the relay.
func TestRelayDropsThePrimarysFramingDefaults(t *testing.T) {
	policies := map[string][]string{
		"/api/downloads/default": {"frame-ancestors 'self'"},
		"/api/downloads/sandbox": {"sandbox"},
		"/api/downloads/both":    {"frame-ancestors 'self'", "sandbox"},
		"/api/downloads/mixed":   {"frame-ancestors 'self'; sandbox"},
	}
	want := map[string][]string{
		"/api/downloads/default": nil,
		"/api/downloads/sandbox": {"sandbox"},
		"/api/downloads/both":    {"sandbox"},
		"/api/downloads/mixed":   {"frame-ancestors 'self'; sandbox"},
	}
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("X-Frame-Options", "SAMEORIGIN")
		w.Header().Set("X-Content-Type-Options", "nosniff")
		for _, p := range policies[r.URL.Path] {
			w.Header().Add("Content-Security-Policy", p)
		}
	}))
	defer upstream.Close()
	for path, csp := range want {
		w := httptest.NewRecorder()
		newRouter(t, upstream.URL).ServeHTTP(w, httptest.NewRequest(http.MethodGet, path, nil))
		if got := w.Header().Values("Content-Security-Policy"); !slices.Equal(got, csp) {
			t.Errorf("%s: CSP = %q, want %q", path, got, csp)
		}
		if w.Header().Get("X-Frame-Options") != "" || w.Header().Get("X-Content-Type-Options") != "nosniff" {
			t.Errorf("%s: headers = %v", path, w.Header())
		}
	}
}

func TestFallbackAnswersOnlyWhenThePrimaryIsUnreachable(t *testing.T) {
	gin.SetMode(gin.TestMode)
	primary := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusTeapot) }))
	relay, err := New(primary.URL)
	if err != nil {
		t.Fatal(err)
	}
	r := gin.New()
	r.GET("/x", func(c *gin.Context) {
		c.Request = c.Request.WithContext(WithFallback(c.Request.Context(), func() { c.String(http.StatusOK, "own") }))
		relay(c)
	})
	for _, want := range []int{http.StatusTeapot, http.StatusOK} {
		w := httptest.NewRecorder()
		r.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/x", nil))
		if w.Code != want {
			t.Fatalf("status = %d, want %d", w.Code, want)
		}
		primary.Close()
	}
}
