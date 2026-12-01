package middleware

import (
	"compress/gzip"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/gin-gonic/gin"
)

func newGzipTestRouter() *gin.Engine {
	gin.SetMode(gin.TestMode)
	r := gin.New()
	r.Use(Gzip())
	r.GET("/api/json", func(c *gin.Context) {
		c.JSON(http.StatusOK, gin.H{"msg": strings.Repeat("jackui ", 50)})
	})
	r.GET("/api/sse", func(c *gin.Context) {
		c.Header("Content-Type", "text/event-stream")
		_, _ = c.Writer.WriteString("data: hello\n\n")
		c.Writer.Flush()
	})
	r.GET("/api/binary", func(c *gin.Context) {
		c.Data(http.StatusOK, "application/octet-stream", []byte("rawbytes"))
	})
	r.GET("/api/empty", func(c *gin.Context) {
		c.Status(http.StatusNoContent)
	})
	r.GET("/api/stream/abc/0", func(c *gin.Context) {
		c.Data(http.StatusOK, "application/json", []byte(`{"bypass":true}`))
	})
	r.GET("/api/precompressed", func(c *gin.Context) {
		c.Header("Content-Encoding", "br")
		c.Data(http.StatusOK, "application/json", []byte("already"))
	})
	return r
}

func TestGzipCompressesJSON(t *testing.T) {
	r := newGzipTestRouter()
	req := httptest.NewRequest(http.MethodGet, "/api/json", nil)
	req.Header.Set("Accept-Encoding", "gzip, deflate")
	w := httptest.NewRecorder()
	r.ServeHTTP(w, req)

	if w.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200", w.Code)
	}
	if got := w.Header().Get("Content-Encoding"); got != "gzip" {
		t.Fatalf("Content-Encoding = %q, want gzip", got)
	}
	if got := w.Header().Get("Vary"); !strings.Contains(got, "Accept-Encoding") {
		t.Fatalf("Vary = %q, want Accept-Encoding", got)
	}
	gr, err := gzip.NewReader(w.Body)
	if err != nil {
		t.Fatalf("gzip.NewReader: %v", err)
	}
	defer gr.Close()
	body, err := io.ReadAll(gr)
	if err != nil {
		t.Fatalf("read gzip: %v", err)
	}
	if !strings.Contains(string(body), "jackui") {
		t.Fatalf("unexpected decoded body: %q", string(body))
	}
}

func TestGzipSkipsNonGzipClientsAndMedia(t *testing.T) {
	r := newGzipTestRouter()

	cases := []struct {
		name   string
		method string
		path   string
		header map[string]string
	}{
		{"no accept-encoding", http.MethodGet, "/api/json", nil},
		{"head request", http.MethodHead, "/api/json", map[string]string{"Accept-Encoding": "gzip"}},
		{"range request", http.MethodGet, "/api/json", map[string]string{"Accept-Encoding": "gzip", "Range": "bytes=0-10"}},
		{"sse accept header", http.MethodGet, "/api/sse", map[string]string{"Accept-Encoding": "gzip", "Accept": "text/event-stream"}},
		{"sse content-type", http.MethodGet, "/api/sse", map[string]string{"Accept-Encoding": "gzip"}},
		{"binary content-type", http.MethodGet, "/api/binary", map[string]string{"Accept-Encoding": "gzip"}},
		{"204 no content", http.MethodGet, "/api/empty", map[string]string{"Accept-Encoding": "gzip"}},
		{"stream route bypass", http.MethodGet, "/api/stream/abc/0", map[string]string{"Accept-Encoding": "gzip"}},
		{"already encoded", http.MethodGet, "/api/precompressed", map[string]string{"Accept-Encoding": "gzip"}},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			req := httptest.NewRequest(tc.method, tc.path, nil)
			for k, v := range tc.header {
				req.Header.Set(k, v)
			}
			w := httptest.NewRecorder()
			r.ServeHTTP(w, req)
			if tc.name == "already encoded" {
				if got := w.Header().Get("Content-Encoding"); got != "br" {
					t.Fatalf("Content-Encoding = %q, want br", got)
				}
				return
			}
			if got := w.Header().Get("Content-Encoding"); got != "" {
				t.Fatalf("Content-Encoding = %q, want empty", got)
			}
		})
	}
}

func TestAcceptsGzipQuality(t *testing.T) {
	for _, tc := range []struct {
		header string
		want   bool
	}{
		{"gzip", true}, {"br, gzip;q=0.5", true}, {"gzip;q=0", false}, {"gzip;q=0.0", false}, {"x-gzip", false}, {"gzip;q=invalid", false},
	} {
		t.Run(tc.header, func(t *testing.T) {
			if got := acceptsGzip(tc.header); got != tc.want {
				t.Fatalf("got %v, want %v", got, tc.want)
			}
		})
	}
}
