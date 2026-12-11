package handlers

import (
	"context"
	"errors"
	"log"
	"net"
	"net/http"
	"net/url"
	"time"

	"github.com/lgldsilva/jackui/internal/netguard"
)

// errFetchFailed is the only upstream failure a caller ever sees. The route is
// a GET any account (guest included) can hit with an arbitrary URL, so echoing
// the dial error or the target's HTTP status would turn it into a scanner of
// the private network; the detail goes to the server log instead.
const errFetchFailed = "failed to download .torrent"

// newConvertClient builds the client that fetches the user-supplied .torrent
// URL. Every dial — redirect hops included — goes through the shared SSRF
// guard (internal/netguard): non-public targets are refused unless their exact
// host:port is trusted (Jackett, plus JACKUI_TRUSTED_FETCH_ADDRS). The body is
// capped at torrentcap.MaxBytes (shared by every .torrent entry point).
//
// CheckRedirect returns ErrUseLastResponse so the client NEVER follows a redirect
// on its own: indexer links (Jackett /dl/magnetdownload, /dl/damagnet) answer with
// a 302 to a `magnet:` URI, and the default client would try to dial the `magnet`
// scheme (no host) and fail with a 502. resolveTorrentToMagnet inspects each hop
// instead — capturing a magnet Location, or following http(s) ones manually (still
// through this guarded transport).
func newConvertClient(trusted []string) *http.Client {
	tr := netguard.NewTransport(trusted...)
	tr.DisableKeepAlives = true // one client per request: don't leak idle conns
	return &http.Client{
		Timeout: 30 * time.Second,
		CheckRedirect: func(_ *http.Request, _ []*http.Request) error {
			return http.ErrUseLastResponse
		},
		Transport: tr,
	}
}

// logFetchFailure records why a fetch failed without the URL itself (indexer
// links carry the Jackett apikey). A refused non-public target names the
// host:port and the knob that would trust it.
func logFetchFailure(target string, err error) {
	var blocked *netguard.BlockedAddrError
	if errors.As(err, &blocked) {
		log.Printf("[WARN] convert: refused .torrent fetch to non-public %q (%s); add it to %s if it is a trusted .torrent source",
			blocked.Addr, blocked.IP, netguard.TrustedAddrsEnv)
		return
	}
	log.Printf("[WARN] convert: .torrent fetch to %q failed: %q", fetchHost(target), describeFetchErr(err))
}

// describeFetchErr keeps only error text that can't carry upstream-controlled
// content: dial/DNS failures name an address, timeouts name nothing. Anything
// else (e.g. net/http's "failed to parse Location header", which quotes the raw
// redirect target and its keys) is reduced to a fixed description.
func describeFetchErr(err error) string {
	var opErr *net.OpError
	var dnsErr *net.DNSError
	switch {
	case errors.Is(err, context.DeadlineExceeded):
		return "timeout"
	case errors.Is(err, context.Canceled):
		return "canceled"
	case errors.As(err, &dnsErr):
		return dnsErr.Error()
	case errors.As(err, &opErr):
		return opErr.Error()
	default:
		return "request failed (detail withheld: may quote upstream data)"
	}
}

func responseHost(resp *http.Response) string {
	if resp.Request == nil || resp.Request.URL == nil {
		return "(unknown host)"
	}
	return resp.Request.URL.Host
}

// fetchHost returns the host[:port] of raw for logging, never path or query.
func fetchHost(raw string) string {
	if u, err := url.Parse(raw); err == nil && u.Host != "" {
		return u.Host
	}
	return "(unparseable URL)"
}

func fetchHop(ctx context.Context, client *http.Client, target string) (*http.Response, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, target, nil)
	if err != nil {
		return nil, err
	}
	return client.Do(req)
}
