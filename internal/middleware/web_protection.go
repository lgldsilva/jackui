package middleware

import (
	"log"
	"sync"

	"github.com/gin-gonic/gin"
)

// WebProtection is the browser-facing policy of the whole router: who may
// frame the app, read it cross-origin and send it state-changing requests.
// Native clients send no Origin header and are unaffected by it.
type WebProtection struct {
	// BaseURL is the public URL; its origin and host are always allowed.
	BaseURL string
	// AllowedOrigins may read the API cross-origin and send mutations.
	AllowedOrigins []string
	// AllowedHosts lists the Host names this node expects. Empty = no check.
	AllowedHosts []string
	// FrameAncestors lists extra origins that may frame the app, or "off".
	FrameAncestors []string
	// TrustedProxies (IPs/CIDRs) are the peers whose X-Forwarded-Host counts.
	TrustedProxies []string
	OriginCheckOff bool
	// RelayHeader marks a request an edge node already checked.
	RelayHeader string
	// IsMediaPath reports the routes that accept a ?token= credential.
	IsMediaPath func(path string) bool
	// MediaTokens is true when that token is really verified (auth enabled).
	MediaTokens bool
}

// Handlers returns the middleware chain, in the order it must run.
func (p WebProtection) Handlers() []gin.HandlerFunc {
	s := newSite(p)
	chain := []gin.HandlerFunc{securityHeaders(p.FrameAncestors)}
	if len(p.AllowedHosts) > 0 {
		chain = append(chain, warnUnknownHosts(p, s))
	}
	chain = append(chain, crossOriginReads(p, s))
	if p.OriginCheckOff {
		log.Printf("WARNING: JACKUI_ORIGIN_CHECK is off: state-changing requests are accepted from any origin")
		return chain
	}
	return append(chain, originCheck(p, s))
}

const (
	maxLoggedValues   = 64
	maxLoggedValueLen = 100
)

// onceLog logs each distinct client-supplied value once and holds a bounded
// number of them, so a client cycling values fills neither memory nor the log.
type onceLog struct {
	mu   sync.Mutex
	seen map[string]struct{}
}

func (o *onceLog) printf(format, value string) {
	if len(value) > maxLoggedValueLen {
		value = value[:maxLoggedValueLen]
	}
	if !o.first(value) {
		return
	}
	log.Printf(format, value)
}

func (o *onceLog) first(value string) bool {
	o.mu.Lock()
	defer o.mu.Unlock()
	if _, known := o.seen[value]; known || len(o.seen) >= maxLoggedValues {
		return false
	}
	if o.seen == nil {
		o.seen = make(map[string]struct{})
	}
	o.seen[value] = struct{}{}
	return true
}
