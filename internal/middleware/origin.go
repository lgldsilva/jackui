package middleware

import (
	"log"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"strings"
)

// webOrigin is a parsed Origin header, or the origin part of a configured URL.
type webOrigin struct {
	id   string // canonical scheme://host[:port], default port dropped
	host string // host[:port]
	http bool   // http or https, i.e. comparable with a Host header
}

// parseOrigin accepts any scheme with a host (https://x, app://x,
// chrome-extension://id). Opaque origins ("null", file://) and "*" name no
// one in particular, so they never parse.
func parseOrigin(raw string) (webOrigin, bool) {
	u, err := url.Parse(strings.TrimSpace(raw))
	if err != nil || u.Scheme == "" || u.Hostname() == "" || strings.ContainsAny(u.Host, ";,'\" ") {
		return webOrigin{}, false
	}
	host, port := splitHost(u.Host)
	if (u.Scheme == "https" && port == "443") || (u.Scheme == "http" && port == "80") {
		port = ""
	}
	hostport := joinHost(host, port)
	return webOrigin{
		id:   u.Scheme + "://" + hostport,
		host: hostport,
		http: u.Scheme == "http" || u.Scheme == "https",
	}, true
}

// splitHost separates and canonicalizes host[:port]: lower case, no trailing
// dot, no brackets, one spelling per IPv6 address.
func splitHost(hostport string) (host, port string) {
	host, port, err := net.SplitHostPort(hostport)
	if err != nil {
		host, port = hostport, ""
	}
	host = strings.ToLower(strings.TrimSuffix(strings.Trim(host, "[]"), "."))
	if ip, err := netip.ParseAddr(host); err == nil {
		host = ip.String()
	}
	return host, port
}

func joinHost(host, port string) string {
	if strings.Contains(host, ":") {
		host = "[" + host + "]"
	}
	if port == "" {
		return host
	}
	return host + ":" + port
}

// sameHost compares hosts and ignores the scheme: behind a TLS-terminating
// proxy the server sees http while the browser says https, and requiring them
// to agree would lock out every proxy that does not announce its scheme.
func sameHost(a, b string) bool {
	return withoutDefaultPort(a) == withoutDefaultPort(b)
}

func withoutDefaultPort(hostport string) string {
	host, port := splitHost(hostport)
	if port == "80" || port == "443" {
		port = ""
	}
	return joinHost(host, port)
}

// site is what this node answers for: its allowed origins and the proxies it
// lets rename it.
type site struct {
	allowed map[string]bool
	proxies []netip.Prefix
}

func newSite(p WebProtection) *site {
	s := &site{allowed: map[string]bool{}, proxies: parseProxies(p.TrustedProxies)}
	if o, ok := parseOrigin(p.BaseURL); ok {
		s.allowed[o.id] = true
	}
	for _, id := range originList("JACKUI_ALLOWED_ORIGINS", p.AllowedOrigins) {
		s.allowed[id] = true
	}
	return s
}

// originList canonicalizes a configured list, dropping what is not an origin.
func originList(name string, raw []string) []string {
	var out []string
	for _, v := range raw {
		o, ok := parseOrigin(v)
		if !ok {
			log.Printf("WARNING: %s: ignoring %q, which is not an origin (want scheme://host[:port])", name, v)
			continue
		}
		out = append(out, o.id)
	}
	return out
}

// parseProxies follows gin's rule for the same setting (applyTrustedProxies):
// one invalid entry means no proxy is trusted.
func parseProxies(raw []string) []netip.Prefix {
	var out []netip.Prefix
	for _, v := range raw {
		if ip, err := netip.ParseAddr(v); err == nil {
			out = append(out, netip.PrefixFrom(ip, ip.BitLen()))
			continue
		}
		prefix, err := netip.ParsePrefix(v)
		if err != nil {
			return nil
		}
		out = append(out, prefix)
	}
	return out
}

func (s *site) trustsPeer(r *http.Request) bool {
	peer, err := netip.ParseAddrPort(r.RemoteAddr)
	if err != nil {
		return false
	}
	for _, p := range s.proxies {
		if p.Contains(peer.Addr().Unmap()) {
			return true
		}
	}
	return false
}

// publicHost is the host the client asked for: the first X-Forwarded-Host
// value when a trusted proxy sent it, the Host header otherwise.
func (s *site) publicHost(r *http.Request) string {
	if s.trustsPeer(r) {
		first, _, _ := strings.Cut(r.Header.Get("X-Forwarded-Host"), ",")
		if first = strings.TrimSpace(first); first != "" {
			return first
		}
	}
	return r.Host
}
