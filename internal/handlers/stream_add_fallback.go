package handlers

import (
	"context"
	"encoding/hex"
	"errors"
	"log"
	"strings"

	"github.com/lgldsilva/jackui/internal/streamer"
)

const btihMagnetPrefix = "magnet:?xt=urn:btih:"

// streamAddFallbackMagnet returns a bare info_hash magnet for an http(s)
// .torrent source when the caller also supplied a 40-hex info_hash. Indexer
// links are node-local (a favorite saved on the edge points at the edge's
// Jackett, a Docker name other nodes can't resolve) and expire, but the hash
// identifies the torrent anywhere: the streamer resolves it cache-first, then
// through the swarm. The hash is validated strictly so caller text is never
// spliced into the magnet (no extra tr=/x.pe parameters).
func streamAddFallbackMagnet(src, infoHash string) (string, bool) {
	low := strings.ToLower(strings.TrimSpace(src))
	if !strings.HasPrefix(low, "http://") && !strings.HasPrefix(low, "https://") {
		return "", false
	}
	h := strings.ToLower(strings.TrimSpace(infoHash))
	if len(h) != 40 {
		return "", false
	}
	if _, err := hex.DecodeString(h); err != nil {
		return "", false
	}
	return btihMagnetPrefix + h, true
}

// addWithHashFallback is Streamer.Add plus one retry by info_hash when the
// .torrent fetch failed. It returns the source that worked (the bare magnet
// after a fallback, so the library keeps a portable source instead of the
// dead link). If the retry fails too, the ORIGINAL fetch error is returned so
// the response stays the generic "failed to fetch .torrent".
func addWithHashFallback(ctx context.Context, s *streamer.Streamer, req streamAddReq) (*streamer.TorrentInfo, string, error) {
	info, err := s.Add(ctx, req.Magnet)
	if err == nil || !errors.Is(err, streamer.ErrTorrentFetch) {
		return info, req.Magnet, err
	}
	magnet, ok := streamAddFallbackMagnet(req.Magnet, req.InfoHash)
	if !ok {
		return nil, "", err
	}
	log.Printf("[stream/add] .torrent fetch failed for %q, retrying by info_hash %s",
		sourcePreview(req.Magnet), strings.TrimPrefix(magnet, btihMagnetPrefix))
	info, ferr := s.Add(ctx, magnet)
	if ferr != nil {
		log.Printf("[stream/add] info_hash fallback failed: %q", ferr.Error())
		return nil, "", err
	}
	return info, magnet, nil
}
