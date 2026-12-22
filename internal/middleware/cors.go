package middleware

import (
	"net/http"

	"github.com/gin-contrib/cors"
	"github.com/gin-gonic/gin"
)

// headerRPCSession is the Transmission handshake header (transmissionrpc).
const headerRPCSession = "X-Transmission-Session-Id"

// crossOriginReads is the router-wide CORS policy; handlers must not set
// Access-Control-* themselves. Listed origins get the whole API. Media routes
// are also readable by whoever holds a ?token=: a media receiver loads from an
// origin that cannot be known in advance, and the token is the credential.
// Credentials are never allowed: the refresh cookie stays
// same-origin. An unlisted origin gets its response without CORS headers.
func crossOriginReads(p WebProtection, s *site) gin.HandlerFunc {
	api, media := apiCORS(), mediaCORS()
	return func(c *gin.Context) {
		c.Writer.Header().Add("Vary", "Origin")
		raw := c.GetHeader("Origin")
		if raw == "" {
			return
		}
		o, _ := parseOrigin(raw)
		switch {
		case s.allowed[o.id]:
			api(c)
		case p.mediaReadable(c.Request):
			media(c)
		case requestedMethod(c.Request) != c.Request.Method:
			c.AbortWithStatus(http.StatusForbidden)
		}
	}
}

// requestedMethod is the method a preflight asks about, or the request's own.
func requestedMethod(r *http.Request) string {
	if m := r.Header.Get("Access-Control-Request-Method"); r.Method == http.MethodOptions && m != "" {
		return m
	}
	return r.Method
}

func (p WebProtection) mediaReadable(r *http.Request) bool {
	m := requestedMethod(r)
	return p.MediaTokens && (m == http.MethodGet || m == http.MethodHead) &&
		p.IsMediaPath != nil && p.IsMediaPath(r.URL.Path) && r.URL.Query().Get("token") != ""
}

// apiCORS: PATCH and the X-JackUI-* family exist for native clients (issue
// #201). Browsers do not expand the suffix pattern, so the headers in use are
// also listed by name. A web Transmission frontend has to read the session id
// from the 409 and send it back. X-Forwarded-Host and the edge relay header
// must stay out of AllowHeaders: originCheck relies on pages not sending them.
func apiCORS() gin.HandlerFunc {
	return cors.New(cors.Config{
		AllowOriginFunc: func(string) bool { return true }, // decided by crossOriginReads
		AllowMethods:    []string{"GET", "POST", "PUT", "PATCH", "DELETE", "OPTIONS"},
		AllowHeaders:    []string{"Origin", "Content-Type", "Accept", "Authorization", "Range", HeaderRequestID, "X-JackUI-*", "X-JackUI-Incognito", "X-JackUI-Reveal-Hidden", headerRPCSession},
		ExposeHeaders:   []string{"Content-Length", "Content-Range", "Accept-Ranges", HeaderRequestID, headerRPCSession},
	})
}

func mediaCORS() gin.HandlerFunc {
	return cors.New(cors.Config{
		AllowAllOrigins: true,
		AllowMethods:    []string{"GET", "HEAD", "OPTIONS"},
		AllowHeaders:    []string{"Origin", "Accept", "Content-Type", "Range"},
		ExposeHeaders:   []string{"Content-Length", "Content-Range", "Accept-Ranges"},
	})
}
