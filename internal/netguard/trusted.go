package netguard

import (
	"net"
	"strconv"
	"strings"
)

// TrustedAddrsEnv names the operator knob listing extra internal host:port
// entries that server-side fetches may reach (comma-separated).
const TrustedAddrsEnv = "JACKUI_TRUSTED_FETCH_ADDRS"

// ParseTrustedAddrs splits a comma-separated host:port list, normalising the
// host to lower case. Entries without an explicit port are rejected (trusting
// a whole host would expose every other service on it) and returned in
// invalid so the caller can report them.
func ParseTrustedAddrs(raw string) (addrs, invalid []string) {
	for _, entry := range strings.Split(raw, ",") {
		entry = strings.TrimSpace(entry)
		if entry == "" {
			continue
		}
		host, port, err := net.SplitHostPort(entry)
		if err != nil || host == "" || !validPort(port) {
			invalid = append(invalid, entry)
			continue
		}
		addrs = append(addrs, net.JoinHostPort(strings.ToLower(host), port))
	}
	return addrs, invalid
}

func validPort(p string) bool {
	n, err := strconv.Atoi(p)
	return err == nil && n > 0 && n <= 65535
}
