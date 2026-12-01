package middleware

import (
	"compress/gzip"
	"io"
	"net/http"
	"strings"
	"sync"

	"github.com/gin-gonic/gin"
)

var gzipWriterPool = sync.Pool{
	New: func() any {
		w, _ := gzip.NewWriterLevel(io.Discard, gzip.DefaultCompression)
		return w
	},
}

// Gzip selectively compresses JSON, text, JS, CSS, SVG, VTT and M3U8 responses
// for clients advertising Accept-Encoding: gzip. Streaming media, Range
// requests, SSE (text/event-stream) and already-compressed payloads pass
// through untouched.
func Gzip() gin.HandlerFunc {
	return func(c *gin.Context) {
		if shouldSkipGzipRequest(c.Request) {
			c.Next()
			return
		}
		gw := &gzipResponseWriter{ResponseWriter: c.Writer}
		c.Writer = gw
		defer gw.close()
		c.Next()
	}
}

func shouldSkipGzipRequest(r *http.Request) bool {
	if r.Method == http.MethodHead {
		return true
	}
	if !strings.Contains(r.Header.Get("Accept-Encoding"), "gzip") {
		return true
	}
	if r.Header.Get("Range") != "" || r.Header.Get("Upgrade") != "" {
		return true
	}
	if strings.Contains(r.Header.Get("Accept"), "text/event-stream") {
		return true
	}
	p := r.URL.Path
	return strings.HasPrefix(p, "/api/stream/") ||
		strings.HasPrefix(p, "/api/local/file") ||
		strings.HasPrefix(p, "/api/local/hls/") ||
		strings.HasPrefix(p, "/api/preview/")
}

func isCompressibleType(ct string) bool {
	ct = strings.ToLower(strings.TrimSpace(ct))
	if idx := strings.IndexByte(ct, ';'); idx >= 0 {
		ct = strings.TrimSpace(ct[:idx])
	}
	if ct == "" || ct == "text/event-stream" {
		return false
	}
	switch ct {
	case "application/json",
		"application/javascript",
		"application/xml",
		"application/vnd.apple.mpegurl",
		"application/x-mpegurl",
		"image/svg+xml":
		return true
	}
	return strings.HasPrefix(ct, "text/")
}

type gzipResponseWriter struct {
	gin.ResponseWriter
	gz          *gzip.Writer
	decided     bool
	compressing bool
	statusCode  int
}

func (w *gzipResponseWriter) WriteHeader(code int) {
	w.statusCode = code
	// Defer deciding compression and forwarding WriteHeader until Write or
	// WriteHeaderNow: Gin's c.JSON/c.Data call WriteHeader before setting
	// Content-Type.
	w.ResponseWriter.WriteHeader(code)
}

func (w *gzipResponseWriter) WriteHeaderNow() {
	if !w.decided {
		code := w.statusCode
		if code == 0 {
			code = http.StatusOK
		}
		w.decide(code, nil)
	}
	w.ResponseWriter.WriteHeaderNow()
}

func (w *gzipResponseWriter) Write(b []byte) (int, error) {
	if !w.decided {
		code := w.statusCode
		if code == 0 {
			code = http.StatusOK
		}
		w.decide(code, b)
	}
	if w.compressing && w.gz != nil {
		return w.gz.Write(b)
	}
	return w.ResponseWriter.Write(b)
}

func (w *gzipResponseWriter) WriteString(s string) (int, error) {
	return w.Write([]byte(s))
}

func (w *gzipResponseWriter) Flush() {
	if w.gz != nil {
		_ = w.gz.Flush()
	}
	w.ResponseWriter.Flush()
}

func (w *gzipResponseWriter) decide(code int, sniff []byte) {
	w.decided = true
	if code < 200 || code == http.StatusNoContent || code == http.StatusNotModified {
		return
	}
	h := w.Header()
	if h.Get("Content-Encoding") != "" {
		return
	}
	ct := h.Get("Content-Type")
	if ct == "" && len(sniff) > 0 {
		ct = http.DetectContentType(sniff)
	}
	if !isCompressibleType(ct) {
		return
	}
	h.Del("Content-Length")
	h.Set("Content-Encoding", "gzip")
	h.Add("Vary", "Accept-Encoding")
	gz := gzipWriterPool.Get().(*gzip.Writer)
	gz.Reset(w.ResponseWriter)
	w.gz = gz
	w.compressing = true
}

func (w *gzipResponseWriter) close() {
	if w.gz != nil {
		_ = w.gz.Close()
		w.gz.Reset(io.Discard)
		gzipWriterPool.Put(w.gz)
		w.gz = nil
	}
}
