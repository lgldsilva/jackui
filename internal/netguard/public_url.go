package netguard

import (
	"context"
	"net"
	"net/url"
	"time"
)

// HostResolver is net.DefaultResolver's lookup.
type HostResolver interface {
	LookupIPAddr(ctx context.Context, host string) ([]net.IPAddr, error)
}

const publicLookupTimeout = 3 * time.Second

// PublicURLHost reports whether every address the URL's host resolves to is
// public (IsBlockedIP false): the check for a URL the server will contact on
// a user's behalf without the dial guard, such as a BitTorrent tracker
// announced by the torrent library. An unresolvable host is not public. It
// is a point-in-time check: the library resolves again when it announces.
func PublicURLHost(ctx context.Context, r HostResolver, raw string) bool {
	u, err := url.Parse(raw)
	if err != nil || u.Hostname() == "" {
		return false
	}
	host := u.Hostname()
	if ip := net.ParseIP(host); ip != nil {
		return !IsBlockedIP(ip)
	}
	if r == nil {
		r = net.DefaultResolver
	}
	lctx, cancel := context.WithTimeout(ctx, publicLookupTimeout)
	defer cancel()
	addrs, err := r.LookupIPAddr(lctx, host)
	if err != nil || len(addrs) == 0 {
		return false
	}
	for _, a := range addrs {
		if IsBlockedIP(a.IP) {
			return false
		}
	}
	return true
}
