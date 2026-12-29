package streamer

import (
	"net"
	"net/netip"
	"net/url"
	"strings"

	"golang.org/x/net/publicsuffix"
)

// sharedHost is the host (and port) of an announce URL as anyone may see it. A
// private tracker may give each account its own subdomain, so only a well-known
// public tracker keeps its whole name; any other is cut to the domain it was
// registered under.
func sharedHost(u *url.URL) string {
	host := strings.TrimSuffix(strings.ToLower(u.Hostname()), ".")
	if _, err := netip.ParseAddr(host); err != nil && !publicTrackerHost(host) {
		host = registeredDomain(host)
	}
	if port := u.Port(); port != "" {
		return net.JoinHostPort(host, port)
	}
	if strings.Contains(host, ":") {
		return "[" + host + "]"
	}
	return host
}

func publicTrackerHost(host string) bool {
	for _, tier := range publicTrackers {
		for _, raw := range tier {
			if u, err := url.Parse(raw); err == nil && u.Hostname() == host {
				return true
			}
		}
	}
	return false
}

// registeredDomain is host's registry suffix and one label before it. Suffixes
// that a company hands out (duckdns.org) do not count: the label before one of
// those is the account's.
func registeredDomain(host string) string {
	suffix, registry := publicsuffix.PublicSuffix(host)
	for !registry {
		_, parent, ok := strings.Cut(suffix, ".")
		if !ok {
			break // a name outside the public DNS
		}
		suffix, registry = publicsuffix.PublicSuffix(parent)
	}
	rest, ok := strings.CutSuffix(host, "."+suffix)
	if !ok {
		return host
	}
	return rest[strings.LastIndex(rest, ".")+1:] + "." + suffix
}
