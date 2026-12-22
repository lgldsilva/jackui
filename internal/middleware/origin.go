package middleware

import (
	"log"
	"net"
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

// sameHost reports whether an origin's host is the one the request was sent
// to. The scheme is ignored: behind a TLS-terminating proxy the server sees
// http while the browser says https. A received host without a port is compared
// by name, because common proxy settings (nginx $host) strip the port.
func sameHost(origin, received string) bool {
	originName, originPort := splitHost(origin)
	name, port := splitHost(received)
	return name != "" && originName == name && (port == "" || effectivePort(originPort) == effectivePort(port))
}

// effectivePort folds the two default ports, for the same TLS reason.
func effectivePort(port string) string {
	if port == "80" || port == "443" {
		return ""
	}
	return port
}

// site is what this node answers for.
type site struct {
	allowed map[string]bool // origin ids
}

func newSite(p WebProtection) *site {
	s := &site{allowed: map[string]bool{}}
	if o, ok := parseOrigin(p.BaseURL); ok {
		s.allowed[o.id] = true
	} else if p.BaseURL != "" {
		log.Printf("WARNING: JACKUI_BASE_URL %q is not usable as an origin (want scheme://host[:port])", p.BaseURL)
	}
	for _, o := range originList("JACKUI_ALLOWED_ORIGINS", p.AllowedOrigins, func(o webOrigin) bool {
		return !strings.Contains(o.host, "*")
	}) {
		s.allowed[o] = true
	}
	return s
}

// originList canonicalizes a configured list, dropping and reporting what is
// not an origin or not usable for that setting.
func originList(name string, raw []string, usable func(webOrigin) bool) []string {
	var out []string
	for _, v := range raw {
		o, ok := parseOrigin(v)
		if !ok || !usable(o) {
			log.Printf("WARNING: %s: ignoring %q, which is not a usable origin (want scheme://host[:port])", name, v)
			continue
		}
		out = append(out, o.id)
	}
	return out
}
