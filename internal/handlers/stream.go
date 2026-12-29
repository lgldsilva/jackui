package handlers

import (
	"errors"
	"log"
	"net/http"
	"net/url"
	"strings"

	"github.com/anacrolix/torrent/metainfo"
	"github.com/gin-gonic/gin"

	"github.com/lgldsilva/jackui/internal/access"
	"github.com/lgldsilva/jackui/internal/auth"
	"github.com/lgldsilva/jackui/internal/handlers/httpshared"
	"github.com/lgldsilva/jackui/internal/library"
	"github.com/lgldsilva/jackui/internal/middleware"
	"github.com/lgldsilva/jackui/internal/streamer"
	"github.com/lgldsilva/jackui/internal/torrentcap"
)

const errInvalidFileIndex = "invalid file index"

type streamAddReq struct {
	Magnet string `json:"magnet"`
	// Kind is the player's classification ("audio" | "video"), sent by the
	// frontend (detectKind). Persisted so Continue Watching / stats group audio
	// correctly. Empty leaves the column untouched (the Upsert only overwrites
	// kind when non-empty), so an older client doesn't wipe a known value.
	Kind string `json:"kind,omitempty"`
	// InfoHash (optional, 40-hex) lets a failed .torrent URL fetch fall back
	// to a bare-hash magnet — see addWithHashFallback.
	InfoHash string `json:"infoHash,omitempty"`
	heldOnly bool   // set by ownSourceOnly; never bound from the request
}

// normalizeKind whitelists the player's kind hint to the values the library
// column understands ("audio" | "video"); anything else becomes "" so a bogus
// value can't poison the row (and "" leaves the existing column untouched).
func normalizeKind(k string) string {
	switch k {
	case "audio", "video":
		return k
	}
	return ""
}

// persistStreamLibrary upserts the library row for a torrent StreamAdd just
// registered. Split out so the write can be exercised on its own.
func persistStreamLibrary(c *gin.Context, lib *library.Store, req streamAddReq, info *streamer.TorrentInfo) {
	// Reactivating what is already held writes nothing in incognito: flagged, the
	// record would be deleted later and the right to reactivate with it.
	if lib == nil || req.heldOnly && middleware.IsIncognito(c) {
		return
	}
	userID, _, _ := auth.UserIDFromCtx(c)
	ctx, cancel := httpshared.DetachedCtx(c.Request.Context())
	defer cancel()
	_, _ = lib.Upsert(ctx, library.UpsertInput{UserID: userID, InfoHash: info.InfoHash, Magnet: req.Magnet, Name: info.Name, PrimaryFile: info.PrimaryFile, TotalSize: info.TotalSize, Kind: normalizeKind(req.Kind), Incognito: middleware.IsIncognito(c)})
}

// respondAddError answers a failed Add/EnsureActive. A .torrent fetch failure
// gets a fixed message: the source is caller-supplied, so the detail would
// disclose internal addresses and upstream statuses (it stays in the log). A
// fetched .torrent above the shared cap says so (and names the limit) instead.
func respondAddError(c *gin.Context, status int, err error) {
	if errors.Is(err, torrentcap.ErrBusy) {
		httpshared.RespondErrorMessage(c, http.StatusServiceUnavailable, torrentcap.ErrBusy.Error())
		return
	}
	if errors.Is(err, torrentcap.ErrTooLarge) {
		// 502: the upstream document is too big, not the caller's request.
		httpshared.RespondErrorMessage(c, http.StatusBadGateway, torrentcap.TooLargeMessage)
		return
	}
	if errors.Is(err, streamer.ErrTorrentFetch) {
		httpshared.RespondErrorMessage(c, http.StatusBadGateway, streamer.ErrTorrentFetch.Error())
		return
	}
	httpshared.RespondError(c, status, err)
}

// sourcePreview is enough of a stream source to debug the pipeline: a URL is
// cut to scheme://host (path and query may hold credentials), a magnet to its
// info hash (a tracker may hold a passkey).
func sourcePreview(src string) string {
	trimmed := strings.TrimPrefix(strings.TrimSpace(src), "\ufeff") // same BOM the streamer strips
	lower := strings.ToLower(trimmed)
	if strings.HasPrefix(lower, "http://") || strings.HasPrefix(lower, "https://") {
		u, err := url.Parse(trimmed)
		if err != nil {
			return "(unparseable http(s) URL)" // its raw text may hold a passkey
		}
		return u.Scheme + "://" + u.Host
	}
	i := strings.Index(trimmed, "magnet:") // lower may differ in length
	if i < 0 {
		return "(neither a magnet nor an http(s) URL)"
	}
	m, err := metainfo.ParseMagnetV2Uri(trimmed[i:])
	if err != nil {
		return "(unparseable magnet)"
	}
	if !m.InfoHash.Ok {
		return "(v2 magnet)"
	}
	return "magnet:?xt=urn:btih:" + m.InfoHash.Value.HexString()
}

// ownSourceOnly swaps the source of an account that may only reactivate its
// own torrents for the server's record of it; false when it holds none (the
// answer is written).
func ownSourceOnly(c *gin.Context, req *streamAddReq) bool {
	source, restricted := access.ReAddSource(c, req.InfoHash, req.Magnet)
	if !restricted {
		return true
	}
	if source == "" {
		c.JSON(http.StatusForbidden, gin.H{"error": "permission denied", "permission": access.Stream})
		return false
	}
	req.Magnet, req.heldOnly = source, true
	return true
}

// StreamAdd handles POST /api/stream/add — registers a magnet, waits for metadata.
// Side-effect: persists the magnet in the user's library so they can re-play after restart
// or from /favorites without going through a new search.
func StreamAdd(s *streamer.Streamer, lib *library.Store) gin.HandlerFunc {
	return func(c *gin.Context) {
		var req streamAddReq
		if err := c.ShouldBindJSON(&req); err != nil || req.Magnet == "" {
			httpshared.RespondErrorMessage(c, http.StatusBadRequest, "magnet is required")
			return
		}
		if !ownSourceOnly(c, &req) {
			return
		}
		info, used, err := addWithHashFallback(c.Request.Context(), s, req)
		if err != nil {
			// %q escapes control chars (newlines) so a malformed magnet or a
			// parser error echoing user input can't forge log entries.
			log.Printf("[stream/add] failed for %q: %q", sourcePreview(req.Magnet), err.Error())
			respondAddError(c, http.StatusBadGateway, err)
			return
		}
		// An indexer link is node-local and expires: keep the magnet of what it
		// answered instead (library + this user's favorites holding the link).
		userID, _, _ := auth.UserIDFromCtx(c)
		pctx, cancel := httpshared.DetachedCtx(c.Request.Context())
		req.Magnet = portableAfterAdd(pctx, s, req.Magnet, used, info.InfoHash, userID)
		cancel()
		// Persist into the user's library (idempotent upsert). Kind comes from the
		// player (detectKind); empty leaves the column untouched.
		// In incognito mode: still upsert so the entry exists for resume tracking,
		// but mark it with incognito=1 so it is excluded from normal listings and
		// deleted when the user ends their incognito session.
		persistStreamLibrary(c, lib, req, info)
		c.JSON(http.StatusOK, info)
	}
}

// StreamAddTorrentFile handles POST /api/stream/add-file — adds a torrent from uploaded .torrent file.
func StreamAddTorrentFile(s *streamer.Streamer) gin.HandlerFunc {
	return func(c *gin.Context) {
		file, ok := boundedTorrentUpload(c)
		if !ok {
			return
		}
		release, ok := acquireLargeTorrent(c, file.Size)
		if !ok {
			return
		}
		defer release()
		src, err := file.Open()
		if err != nil {
			httpshared.RespondError(c, http.StatusInternalServerError, err)
			return
		}
		defer func() { _ = src.Close() }()

		mi, err := metainfo.Load(src)
		if err != nil {
			httpshared.RespondErrorMessage(c, http.StatusBadRequest, "invalid torrent file: "+err.Error())
			return
		}

		// AddMetainfo drops the handle itself on failure; adding via the raw
		// client and then re-adding by magnet leaked it on every later error.
		info, err := s.AddMetainfo(c.Request.Context(), mi)
		if err != nil {
			httpshared.RespondErrorMessage(c, http.StatusInternalServerError, "failed to add torrent: "+err.Error())
			return
		}

		c.JSON(http.StatusOK, info)
	}
}

// StreamInfo handles GET /api/stream/info/:hash — current torrent state + progress.
func StreamInfo(s *streamer.Streamer) gin.HandlerFunc {
	return func(c *gin.Context) {
		h, ok := bindHash(c)
		if !ok {
			return
		}
		// A poll is monitoring, not use (same reason as the *arr torrent-get):
		// the Files tab refreshes this every ~5s, and treating it as a read
		// would postpone the post-viewer grace drop forever.
		info, err := s.GetUntouched(h)
		if err != nil {
			httpshared.RespondError(c, http.StatusNotFound, err)
			return
		}
		c.JSON(http.StatusOK, info)
	}
}

func parseHash(s string) (metainfo.Hash, error) {
	var h metainfo.Hash
	return h, h.FromHexString(s)
}
