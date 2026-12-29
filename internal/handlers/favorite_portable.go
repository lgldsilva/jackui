package handlers

import (
	"context"
	"log"
	"time"

	"github.com/lgldsilva/jackui/internal/streamer"
)

// portableSourceTimeout bounds the background .torrent fetch a new favorite
// may trigger (the indexer retries 404s for a while).
const portableSourceTimeout = 60 * time.Second

// runFavoriteSourceAsync runs the favorite source rewrite off the request.
// Tests swap it for a synchronous call.
var runFavoriteSourceAsync = func(f func()) { go f() }

// portableAfterAdd is the source StreamAdd keeps for a torrent it just added:
// an http(s) link becomes the magnet of what that link answered (no network: the
// add has just fetched it), so the library — and the user's favorites still
// holding that link — stop depending on a node-local, expiring indexer URL. On any failure
// the source is returned unchanged.
func portableAfterAdd(ctx context.Context, s *streamer.Streamer, original, used, infoHash string, userID int) string {
	if !streamer.IsHTTPSource(original) {
		return used
	}
	portable, err := s.PortableSource(ctx, used, infoHash)
	if err != nil {
		return used
	}
	replaceFavoriteLink(ctx, s, userID, infoHash, portable)
	return portable
}

// makeFavoritePortable rewrites a just-saved favorite whose source is an
// indexer link into a portable magnet: a favorite saved on the edge (ARM)
// otherwise keeps that node's Jackett address and fails on the homelab with
// "failed to fetch .torrent". Needs the favorite's info_hash to match safely.
func makeFavoritePortable(s *streamer.Streamer, userID int, infoHash, src string) {
	if infoHash == "" || !streamer.IsHTTPSource(src) {
		return
	}
	runFavoriteSourceAsync(func() {
		ctx, cancel := context.WithTimeout(context.Background(), portableSourceTimeout)
		defer cancel()
		portable, err := s.PortableSource(ctx, src, infoHash)
		if err != nil {
			// No request-derived text in the log (the link may carry a passkey).
			log.Print("[favorite] could not resolve a portable source; keeping the link")
			return
		}
		replaceFavoriteLink(ctx, s, userID, infoHash, portable)
	})
}

func replaceFavoriteLink(ctx context.Context, s *streamer.Streamer, userID int, infoHash, magnet string) {
	favs := s.Favorites()
	if favs == nil {
		return
	}
	if _, err := favs.ReplaceLinkSource(ctx, userID, infoHash, magnet); err != nil {
		log.Printf("[favorite] replace link source failed: %v", err)
	}
}
