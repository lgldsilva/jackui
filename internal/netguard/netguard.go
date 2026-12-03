// Package netguard holds the SSRF dial guard shared by every server-side fetch
// of a URL the server did not choose (indexer .torrent links, scraped image
// URLs). It lives outside internal/streamer so light packages can use it
// without importing the torrent stack.
package netguard

import (
	"context"
	"errors"
	"fmt"
	"net"
	"net/http"
	"strings"
	"time"
)

// IsBlockedIP reports whether an IP is off-limits for server-side fetches
// (SSRF protection): loopback, private RFC1918/ULA, link-local, and the
// unspecified address. The fetched URLs are public, so blocking these doesn't
// hurt legitimate use but stops a caller from making the server probe the
// internal homelab network or metadata endpoints.
func IsBlockedIP(ip net.IP) bool {
	return ip.IsLoopback() || ip.IsPrivate() || ip.IsLinkLocalUnicast() ||
		ip.IsLinkLocalMulticast() || ip.IsUnspecified()
}

// sameAddr compares two host:port strings case-insensitively on the host.
func sameAddr(a, b string) bool {
	ah, ap, err1 := net.SplitHostPort(a)
	bh, bp, err2 := net.SplitHostPort(b)
	return err1 == nil && err2 == nil && ap == bp && strings.EqualFold(ah, bh)
}

// dialTimeout bounds the TCP connect so an unroutable target fails fast
// instead of eating the caller's whole request timeout.
const dialTimeout = 10 * time.Second

// BlockedAddrError is returned when a dial target resolves to a non-public
// address and is not on the trusted list. Callers use Addr (the host:port that
// was asked for) to tell the operator what to trust, without logging the URL.
type BlockedAddrError struct {
	Addr string
	IP   net.IP
}

func (e *BlockedAddrError) Error() string {
	return fmt.Sprintf("refusing to fetch from non-public address %s", e.IP)
}

// isTrusted reports whether addr matches one of the trusted host:port entries
// exactly (host case-insensitive). Empty entries never match.
func isTrusted(addr string, trusted []string) bool {
	for _, t := range trusted {
		if t != "" && sameAddr(addr, t) {
			return true
		}
	}
	return false
}

// NewTransport returns a transport whose every dial goes through DialContext,
// so redirects are re-validated too. trusted lists the exact host:port entries
// allowed to resolve to a non-public address (none = public targets only).
func NewTransport(trusted ...string) *http.Transport {
	return &http.Transport{
		DialContext: func(ctx context.Context, network, addr string) (net.Conn, error) {
			return DialContext(ctx, network, addr, trusted...)
		},
	}
}

// DialContext resolves addr, refuses it when any resolved IP is non-public
// (unless addr is exactly one of trusted), and dials only the IPs it validated
// so a DNS rebind between check and connect can't swap the target.
func DialContext(ctx context.Context, network, addr string, trusted ...string) (net.Conn, error) {
	host, port, err := net.SplitHostPort(addr)
	if err != nil {
		return nil, err
	}
	ips, err := net.DefaultResolver.LookupIPAddr(ctx, host)
	if err != nil {
		return nil, err
	}
	if !isTrusted(addr, trusted) {
		for _, ip := range ips {
			if IsBlockedIP(ip.IP) {
				return nil, &BlockedAddrError{Addr: addr, IP: ip.IP}
			}
		}
	}
	return dialFirst(ctx, network, ips, port)
}

// dialFirst tries the validated addresses in resolver order and returns the
// first connection, like net.Dialer does for a hostname: a host whose first
// record is unreachable (e.g. AAAA in a container without IPv6) still works.
func dialFirst(ctx context.Context, network string, ips []net.IPAddr, port string) (net.Conn, error) {
	d := net.Dialer{Timeout: dialTimeout}
	var errs []error
	for _, ip := range ips {
		conn, err := d.DialContext(ctx, network, net.JoinHostPort(ip.IP.String(), port))
		if err == nil {
			return conn, nil
		}
		errs = append(errs, err)
		if ctx.Err() != nil {
			break
		}
	}
	if len(errs) == 0 {
		return nil, errors.New("no addresses to dial")
	}
	return nil, errors.Join(errs...)
}
