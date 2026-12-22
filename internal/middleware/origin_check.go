package middleware

import (
	"net/http"
	"strings"

	"github.com/gin-gonic/gin"
)

// ErrOriginRefused is the JSON error for a mutation sent by another site.
const ErrOriginRefused = "cross-origin request refused"

const headerFetchSite = "Sec-Fetch-Site"

const refusedOriginLog = "WARNING: refused a state-changing request from origin %q: " +
	"if this is your own address, set JACKUI_BASE_URL or JACKUI_ALLOWED_ORIGINS (see SECURITY.md; reported once per origin)"

// originCheck answers 403 to state-changing requests a browser sent on behalf
// of another site. Native clients send neither Origin nor Sec-Fetch-Site.
func originCheck(p WebProtection, s *site) gin.HandlerFunc {
	refused := &onceLog{}
	return func(c *gin.Context) {
		if isReadMethod(c.Request.Method) || s.acceptsMutation(c.Request, p.RelayHeader) {
			return
		}
		refused.printf(refusedOriginLog, describeOrigin(c.Request))
		c.AbortWithStatusJSON(http.StatusForbidden, gin.H{"error": ErrOriginRefused})
	}
}

func isReadMethod(method string) bool {
	return method == http.MethodGet || method == http.MethodHead || method == http.MethodOptions
}

func describeOrigin(r *http.Request) string {
	if origin := r.Header.Get("Origin"); origin != "" {
		return origin
	}
	return "no Origin, Sec-Fetch-Site " + r.Header.Get(headerFetchSite)
}

func (s *site) acceptsMutation(r *http.Request, relayHeader string) bool {
	// The edge answers for the browser. A page cannot pose as one: the header
	// needs a preflight, and no CORS grant includes it.
	if relayHeader != "" && r.Header.Get(relayHeader) != "" {
		return true
	}
	// Sec-Fetch-Site is the browser's own verdict and pages cannot set it, so
	// it stays right behind a proxy that rewrites Host. Browsers omit it over
	// plain http and "none" means the user, not a page, started the request.
	verdict := r.Header.Get(headerFetchSite)
	if verdict == "same-origin" || verdict == "none" {
		return true
	}
	origin := r.Header.Get("Origin")
	if origin == "" {
		return verdict == ""
	}
	o, ok := parseOrigin(origin)
	if !ok {
		return false
	}
	return s.allowed[o.id] || (verdict == "" && o.http && namesSite(r, o.host))
}

// namesSite compares the origin with the host the client asked for: the Host
// header, or the first X-Forwarded-Host value when a proxy rewrote it. That
// one counts from any peer, since a page cannot add it either and a client
// that forges it could as well leave Origin out.
func namesSite(r *http.Request, originHost string) bool {
	forwarded, _, _ := strings.Cut(r.Header.Get("X-Forwarded-Host"), ",")
	return sameHost(originHost, r.Host) || sameHost(originHost, strings.TrimSpace(forwarded))
}
