package main

import (
	"log"
	"os"
	"strings"

	"github.com/lgldsilva/jackui/internal/netguard"
)

// trustedFetchAddrsFromEnv reads the operator's extra trusted host:port list
// for server-side .torrent fetches. Invalid entries are reported and skipped
// rather than failing boot: the safe outcome of a typo is "not trusted".
func trustedFetchAddrsFromEnv() []string {
	addrs, invalid := netguard.ParseTrustedAddrs(os.Getenv(netguard.TrustedAddrsEnv))
	if len(invalid) > 0 {
		log.Printf("[WARN] %s: ignoring entries without a valid host:port: %s",
			netguard.TrustedAddrsEnv, strings.Join(invalid, ", "))
	}
	return addrs
}

// trustedFetchAddrs is what /api/convert/torrent-to-magnet trusts per request:
// Jackett (following runtime config changes) plus the operator's list. Converting
// doesn't need the torrent client, so without a streamer it falls back to the
// boot-time Jackett address and list rather than trusting nothing.
func (d *appDeps) trustedFetchAddrs() []string {
	if d.streamSrv != nil {
		return d.streamSrv.TrustedFetchAddrs()
	}
	var out []string
	if d.streamCfg.JackettAddr != "" {
		out = append(out, d.streamCfg.JackettAddr)
	}
	return append(out, d.streamCfg.TrustedFetchAddrs...)
}
