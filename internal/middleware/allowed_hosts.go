package middleware

import (
	"net/netip"

	"github.com/gin-gonic/gin"
)

const unknownHostLog = "WARNING: request for host %q, which is not in JACKUI_ALLOWED_HOSTS " +
	"(served anyway; reported once per host)"

// warnUnknownHosts reports, and never blocks, requests for a host name this
// node does not expect. Loopback is always expected (container health check).
func warnUnknownHosts(p WebProtection, s *site) gin.HandlerFunc {
	expected := expectedHosts(p)
	unknown := &onceLog{}
	return func(c *gin.Context) {
		host, _ := splitHost(s.publicHost(c.Request))
		if !expected[host] && !isLoopback(host) {
			unknown.printf(unknownHostLog, host)
		}
	}
}

func expectedHosts(p WebProtection) map[string]bool {
	expected := map[string]bool{}
	for _, v := range append([]string{p.BaseURL}, p.AllowedHosts...) {
		if o, ok := parseOrigin(v); ok {
			v = o.host
		}
		host, _ := splitHost(v)
		expected[host] = true
	}
	delete(expected, "") // unset BaseURL must not whitelist an empty Host
	return expected
}

func isLoopback(host string) bool {
	if host == "localhost" {
		return true
	}
	ip, err := netip.ParseAddr(host)
	return err == nil && ip.IsLoopback()
}
