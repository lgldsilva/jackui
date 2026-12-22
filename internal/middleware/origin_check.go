package middleware

import (
	"net/http"

	"github.com/gin-gonic/gin"
)

// ErrOriginRefused is the JSON error for a mutation sent by another site.
const ErrOriginRefused = "cross-origin request refused"

const refusedOriginLog = "WARNING: refused a state-changing request from origin %q: " +
	"if this is your own address, set JACKUI_BASE_URL or JACKUI_ALLOWED_ORIGINS (reported once per origin)"

// originCheck answers 403 to state-changing requests a browser sent on behalf
// of another site. A request without Origin does not come from a web page.
func originCheck(p WebProtection, s *site) gin.HandlerFunc {
	refused := &onceLog{}
	return func(c *gin.Context) {
		if isReadMethod(c.Request.Method) || s.acceptsMutation(c.Request, p.RelayHeader) {
			return
		}
		refused.printf(refusedOriginLog, c.GetHeader("Origin"))
		c.AbortWithStatusJSON(http.StatusForbidden, gin.H{"error": ErrOriginRefused})
	}
}

func isReadMethod(method string) bool {
	return method == http.MethodGet || method == http.MethodHead || method == http.MethodOptions
}

func (s *site) acceptsMutation(r *http.Request, relayHeader string) bool {
	origin := r.Header.Get("Origin")
	if origin == "" {
		return true
	}
	// A page can only add this header after a CORS preflight, which unlisted
	// origins never pass; the edge has already checked the browser's origin.
	if relayHeader != "" && r.Header.Get(relayHeader) != "" {
		return true
	}
	// Sec-Fetch-Site is the browser's own verdict and pages cannot set it, so
	// it stays right behind a proxy that rewrites Host. Browsers omit it over
	// plain http and "none" means the user, not a page, started the request.
	site := r.Header.Get("Sec-Fetch-Site")
	if site == "same-origin" || site == "none" {
		return true
	}
	o, ok := parseOrigin(origin)
	if !ok {
		return false
	}
	if s.allowed[o.id] {
		return true
	}
	return site == "" && o.http && (sameHost(o.host, r.Host) || sameHost(o.host, s.publicHost(r)))
}
