package downloads

import "strings"

// fallbackMagnet returns a bare info_hash magnet when src is an http(s) URL (an
// ephemeral indexer .torrent link) and a 40-hex info_hash is known. ok is false
// when no fallback applies — src is already a magnet, or the hash is missing.
func fallbackMagnet(src, infoHash string) (magnet string, ok bool) {
	if infoHash == "" {
		return "", false
	}
	low := strings.ToLower(strings.TrimSpace(src))
	if !strings.HasPrefix(low, "http://") && !strings.HasPrefix(low, "https://") {
		return "", false
	}
	return "magnet:?xt=urn:btih:" + infoHash, true
}
