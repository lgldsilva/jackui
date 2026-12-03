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
// Jackett (following runtime config changes) plus the operator's list. With no
// streamer there is no Jackett address to trust, so only public targets pass.
func (d *appDeps) trustedFetchAddrs() []string {
	if d.streamSrv == nil {
		return nil
	}
	return d.streamSrv.TrustedFetchAddrs()
}
