package middleware

import (
	"slices"
	"strings"

	"github.com/gin-gonic/gin"
)

// securityHeaders sets the response defaults; a handler may still replace one
// (previews serve their own Content-Security-Policy). It deliberately carries
// no script or media policy.
func securityHeaders(frameAncestors []string) gin.HandlerFunc {
	csp, frameOptions := framePolicy(frameAncestors)
	return func(c *gin.Context) {
		c.Header("X-Content-Type-Options", "nosniff")
		// Embedded trailers need a Referer; the origin alone is enough and
		// keeps paths and ?token= out of it.
		c.Header("Referrer-Policy", "strict-origin-when-cross-origin")
		// Header with an empty value deletes, which is what "off" wants.
		c.Header("Content-Security-Policy", csp)
		c.Header("X-Frame-Options", frameOptions)
	}
}

// framePolicy always admits the app itself: PDF and EPUB viewers are
// same-origin iframes. X-Frame-Options cannot name other origins, so it is
// left out as soon as one is configured.
func framePolicy(ancestors []string) (csp, frameOptions string) {
	if slices.ContainsFunc(ancestors, func(v string) bool { return strings.EqualFold(v, "off") }) {
		return "", ""
	}
	extra := originList("JACKUI_FRAME_ANCESTORS", ancestors, func(o webOrigin) bool {
		name, _ := splitHost(o.host)
		return name != "*" // "https://*.example.com" is fine, any host is not
	})
	if len(extra) == 0 {
		return "frame-ancestors 'self'", "SAMEORIGIN"
	}
	return "frame-ancestors 'self' " + strings.Join(extra, " "), ""
}
