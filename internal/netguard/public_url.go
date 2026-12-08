package netguard

import (
	"context"
	"net"
	"net/url"
	"sync"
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

// MaxCheckedURLs caps how many URLs PublicURLs checks: a torrent may list
// hundreds of trackers, and each check can take a DNS lookup.
const MaxCheckedURLs = 32

// PublicURLs returns, in order, the first MaxCheckedURLs of urls that allowed
// accepts (nil: PublicURLHost), checking them concurrently so a slow
// nameserver costs one lookup timeout, not one per URL. ctx cancels the
// checks.
func PublicURLs(ctx context.Context, urls []string, allowed func(context.Context, string) bool) []string {
	if allowed == nil {
		allowed = func(ctx context.Context, u string) bool { return PublicURLHost(ctx, nil, u) }
	}
	if len(urls) > MaxCheckedURLs {
		urls = urls[:MaxCheckedURLs]
	}
	ok := make([]bool, len(urls))
	var wg sync.WaitGroup
	for i, u := range urls {
		wg.Go(func() { ok[i] = allowed(ctx, u) })
	}
	wg.Wait()
	out := make([]string, 0, len(urls))
	for i, u := range urls {
		if ok[i] {
			out = append(out, u)
		}
	}
	return out
}
