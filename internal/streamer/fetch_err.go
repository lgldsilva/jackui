package streamer

import (
	"errors"
	"fmt"
	"net/http"
	"net/url"
)

// ErrTorrentFetch marks a failure fetching a .torrent URL: network, upstream
// status or an unusable body. Handlers answer it with a fixed message — the
// source is caller-supplied, so the detail would disclose internal addresses
// and upstream behaviour.
var ErrTorrentFetch = errors.New("failed to fetch .torrent")

// torrentFetchErr wraps a fetch failure naming only the host. net/http's
// *url.Error embeds the full request URL, which for Jackett links carries the
// apikey injectJackettAPIKey added, so it is unwrapped to its cause.
func torrentFetchErr(host string, err error) error {
	var uerr *url.Error
	if errors.As(err, &uerr) {
		err = uerr.Err
	}
	return fmt.Errorf("%w from %s: %w", ErrTorrentFetch, host, err)
}

// urlHost is the host[:port] of raw for error text, never path or query.
func urlHost(raw string) string {
	if u, err := url.Parse(raw); err == nil && u.Host != "" {
		return u.Host
	}
	return "(unparseable URL)"
}

func responseHost(resp *http.Response) string {
	if resp.Request == nil || resp.Request.URL == nil {
		return "(unknown host)"
	}
	return resp.Request.URL.Host
}
