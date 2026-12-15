package access

import (
	"context"
	"encoding/hex"
	"net/http"
	"strings"

	"github.com/anacrolix/torrent/metainfo"
	"github.com/gin-gonic/gin"
)

// An account that may not add torrents still watches what it already holds,
// and a torrent goes inactive on its own. Reactivating one is the single way
// such an account reaches the torrent client: the handler asks ReAddSource and
// adds the server's record of the torrent, never what the caller sent.

const bareMagnetPrefix = "magnet:?xt=urn:btih:"

func readdRoute(method, route string, d Decision) bool {
	return method == http.MethodPost && route == "/api/stream/add" && d.Permissions[Play]
}

// ReAddSource: restricted is true when the caller may only reactivate its own
// torrents. source is then what to add for the torrent named by infoHash (or
// by magnet when there is no hash), "" when the caller does not hold it.
func ReAddSource(c *gin.Context, infoHash, magnet string) (source string, restricted bool) {
	s, uid, perms, ok := requestScope(c)
	if !ok || perms[Stream] {
		return "", false
	}
	hash := requestedHash(infoHash, magnet)
	if hash == "" {
		return "", true
	}
	return s.heldSource(c.Request.Context(), uid, hash), true
}

// requestedHash is the lower-case v1 info hash named, "" when none is.
func requestedHash(infoHash, magnet string) string {
	h := strings.ToLower(strings.TrimSpace(infoHash))
	if raw, err := hex.DecodeString(h); err == nil && len(raw) == metainfo.HashSize {
		return h
	}
	return magnetHash(magnet)
}

func magnetHash(magnet string) string {
	m, err := metainfo.ParseMagnetUri(strings.TrimSpace(magnet))
	if err != nil || m.InfoHash == (metainfo.Hash{}) {
		return ""
	}
	return m.InfoHash.HexString()
}

// heldSource prefers a magnet recorded with the caller's own entry (it carries
// trackers) and falls back to the bare hash. A failed read holds nothing.
func (s *Service) heldSource(ctx context.Context, uid int, hash string) string {
	rows, err := s.DB.QueryContext(ctx, `SELECT magnet FROM library WHERE user_id=$1 AND lower(info_hash)=$2
		UNION ALL SELECT magnet FROM downloads WHERE user_id=$1 AND lower(info_hash)=$2 AND NOT keep_seeding`, uid, hash)
	if err != nil {
		return ""
	}
	defer func() { _ = rows.Close() }()
	source := ""
	for rows.Next() {
		var magnet string
		if rows.Scan(&magnet) != nil {
			return ""
		}
		if strings.HasPrefix(magnet, "magnet:") && magnetHash(magnet) == hash {
			return magnet
		}
		source = bareMagnetPrefix + hash
	}
	if rows.Err() != nil {
		return ""
	}
	return source
}
