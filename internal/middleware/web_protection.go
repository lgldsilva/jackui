package middleware

import (
	"log"
	"sync"
	"time"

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
	// AllowedHosts lists the Host names this node expects; others are only
	// logged. Empty = no report.
	AllowedHosts []string
	// FrameAncestors lists extra origins that may frame the app, or "off".
	FrameAncestors []string
	OriginCheckOff bool
	// RelayHeader marks a request relayed by an edge node, which is the one
	// that answers for the browser.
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
		chain = append(chain, warnUnknownHosts(p))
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
	onceLogReset      = time.Hour
)

// onceLog logs each distinct client-supplied value once and holds a bounded
// number of them, so a client cycling values fills neither memory nor the log.
// A full set is emptied after onceLogReset: a flood must not hide for good the
// refusal the operator is looking for.
type onceLog struct {
	mu     sync.Mutex
	seen   map[string]struct{}
	fullAt time.Time
	now    func() time.Time // nil = time.Now
}

// warn logs what happened with value and a note. The value is always quoted, so
// a client cannot forge log lines with it.
func (o *onceLog) warn(what, value, note string) {
	if len(value) > maxLoggedValueLen {
		value = value[:maxLoggedValueLen]
	}
	first, full := o.admit(value)
	if first {
		log.Printf("WARNING: %s %q (%s)", what, value, note)
	}
	if full {
		log.Printf("WARNING: further values suppressed for %s after %d of the warnings above", onceLogReset, maxLoggedValues)
	}
}

// admit reports whether value is new and whether it filled the set.
func (o *onceLog) admit(value string) (first, full bool) {
	o.mu.Lock()
	defer o.mu.Unlock()
	now := time.Now
	if o.now != nil {
		now = o.now
	}
	if len(o.seen) >= maxLoggedValues && now().Sub(o.fullAt) >= onceLogReset {
		clear(o.seen)
	}
	if _, known := o.seen[value]; known || len(o.seen) >= maxLoggedValues {
		return false, false
	}
	if o.seen == nil {
		o.seen = make(map[string]struct{})
	}
	o.seen[value] = struct{}{}
	if len(o.seen) < maxLoggedValues {
		return true, false
	}
	o.fullAt = now()
	return true, true
}
