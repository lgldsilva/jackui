// Package edgeproxy forwards requests from an edge node to the primary.
//
// An edge shares the primary's database but not its disks: downloads, their
// destinations, the Transfers dock and the local-files browser all refer to the
// primary's filesystem and are acted on by the primary's worker. The edge
// therefore relays those routes verbatim (method, path, query, body, auth
// headers) and streams the response back unbuffered so media Range reads work.
package edgeproxy

import (
	"context"
	"errors"
	"log"
	"net"
	"net/http"
	"net/http/httputil"
	"net/url"
	"strings"
	"time"

	"github.com/gin-gonic/gin"

	"github.com/lgldsilva/jackui/internal/handlers/httpshared"
)

// HeaderForwardedBy marks a proxied request so a misconfigured primary that
// points back at itself (or at another edge) fails fast instead of looping.
const HeaderForwardedBy = "X-JackUI-Edge-Forwarded"

// dialTimeout keeps a primary that drops packets from holding a request for
// the kernel's own connect timeout (minutes).
const dialTimeout = 3 * time.Second

type fallbackKey struct{}

// WithFallback makes the relay call answer, instead of writing a 502, when the
// primary cannot be reached. Nothing has been written to the client by then.
func WithFallback(ctx context.Context, answer func()) context.Context {
	return context.WithValue(ctx, fallbackKey{}, answer)
}

// New returns a gin handler that relays the request to primaryURL.
func New(primaryURL string) (gin.HandlerFunc, error) {
	target, err := url.Parse(primaryURL)
	if err != nil || (target.Scheme != "http" && target.Scheme != "https") || target.Host == "" {
		return nil, errors.New("edgeproxy: primary URL must be an absolute http(s) URL")
	}
	rp := &httputil.ReverseProxy{
		Rewrite: func(r *httputil.ProxyRequest) {
			r.SetURL(target)
			r.SetXForwarded()
			r.Out.Host = target.Host
			r.Out.Header.Set(HeaderForwardedBy, "1")
			// The edge answers for the browser: it checks the origin itself, and a
			// second set of CORS headers from the primary would void its own.
			r.Out.Header.Del("Origin")
		},
		ModifyResponse: dropFramingDefaults,
		// -1 flushes every write: media bodies and long JSON lists stream through
		// instead of being buffered on the edge.
		FlushInterval: -1,
		Transport: &http.Transport{
			Proxy:       nil,
			DialContext: (&net.Dialer{Timeout: dialTimeout, KeepAlive: 15 * time.Second}).DialContext,
			// A custom dialer turns HTTP/2 off unless asked for.
			ForceAttemptHTTP2: true,
			// Above the primary's own slowest synchronous waits (local HLS
			// master up to 60s, duplicate/walk scans), so the primary's
			// diagnosis reaches the client instead of a bare 502.
			ResponseHeaderTimeout: 3 * time.Minute,
			IdleConnTimeout:       90 * time.Second,
			MaxIdleConnsPerHost:   16,
		},
		ErrorHandler: func(w http.ResponseWriter, r *http.Request, err error) {
			log.Printf("edgeproxy: %s %s → primary failed: %v", r.Method, httpshared.SanitizeForLog(r.URL.Path), err)
			if answer, ok := r.Context().Value(fallbackKey{}).(func()); ok {
				answer()
				return
			}
			w.Header().Set("Content-Type", "application/json; charset=utf-8")
			w.WriteHeader(http.StatusBadGateway)
			_, _ = w.Write([]byte(`{"error":"primary unavailable"}`))
		},
	}
	return func(c *gin.Context) {
		if c.GetHeader(HeaderForwardedBy) != "" {
			c.AbortWithStatusJSON(http.StatusLoopDetected, gin.H{"error": "edge proxy loop: primary URL points at an edge node"})
			return
		}
		rp.ServeHTTP(unwrapWriter{c.Writer}, c.Request)
		c.Abort()
	}, nil
}

// dropFramingDefaults leaves the framing policy to the edge, whose settings may
// differ from the primary's: two policies would combine into the strictest one.
// Any other policy (the sandbox of a preview) belongs to the content and stays.
func dropFramingDefaults(resp *http.Response) error {
	const csp = "Content-Security-Policy"
	policies := resp.Header.Values(csp)
	resp.Header.Del("X-Frame-Options")
	resp.Header.Del(csp)
	for _, p := range policies {
		if !strings.HasPrefix(p, "frame-ancestors ") || strings.Contains(p, ";") {
			resp.Header.Add(csp, p)
		}
	}
	return nil
}

// unwrapWriter hides gin's CloseNotify (which panics when the underlying writer
// lacks it) from ReverseProxy's legacy CloseNotifier probe; cancellation still
// flows through the request context, and Unwrap keeps Flush reachable for
// http.ResponseController.
type unwrapWriter struct{ w gin.ResponseWriter }

func (u unwrapWriter) Header() http.Header         { return u.w.Header() }
func (u unwrapWriter) Write(b []byte) (int, error) { return u.w.Write(b) }
func (u unwrapWriter) WriteHeader(code int)        { u.w.WriteHeader(code) }
func (u unwrapWriter) Unwrap() http.ResponseWriter { return u.w }
