package handlers

import (
	"context"
	"fmt"
	"net/http"
	"os"
	"strings"
	"time"

	"github.com/anacrolix/torrent/metainfo"
	"github.com/gin-gonic/gin"

	"github.com/lgldsilva/jackui/internal/auth"
	"github.com/lgldsilva/jackui/internal/downloads"
	"github.com/lgldsilva/jackui/internal/handlers/httpshared"
	lh "github.com/lgldsilva/jackui/internal/handlers/local"
	"github.com/lgldsilva/jackui/internal/streamer"
)

func StreamFile(s *streamer.Streamer, store *downloads.Store, auto ...StreamAutoHook) gin.HandlerFunc {
	return StreamFileOr(s, store, nil, auto...)
}

// StreamFileOr is StreamFile with the handler that answers for a file this node
// cannot read: neither a finished download on its disk nor a torrent active
// here. An edge passes its relay to the primary; nil answers 404.
func StreamFileOr(s *streamer.Streamer, store *downloads.Store, missing gin.HandlerFunc, auto ...StreamAutoHook) gin.HandlerFunc {
	return func(c *gin.Context) {
		h, ok := bindHash(c)
		if !ok {
			return
		}
		fileIdx, ok := bindFileIndex(c, "file")
		if !ok {
			return
		}
		if serveFromCompletedStore(c, store, s, h, fileIdx) {
			return
		}
		// Auto-subtitle fetch, fire-and-forget: the stream-open path is the only
		// point that knows (hash, fileIdx) — StreamViewerOpen's request carries no
		// file index (lane F2 decision). The kick runs ONLY on the live-streamer
		// serve path — after the completed-store early-return above (a direct
		// m3u/VLC fetch of a finished download has the torrent inactive, so the
		// kicked fetch would fail OS hash + name lookup, fire SearchAuto with an
		// empty query and persist a TERMINAL junk row that blocks every future
		// auto-subtitle attempt) and only when fileIdx is inside the active
		// torrent's file list (an out-of-range index can never be served, so it
		// must never be kicked). StartTorrent spawns its own goroutine and
		// self-gates on the auto-fetch setting + per-item dedup, so this adds zero
		// latency and zero OpenSubtitles traffic when off/already running.
		if len(auto) > 0 && auto[0].Meta != nil && auto[0].Fetcher != nil {
			// NumFiles, not Get: this runs on EVERY Range request and Get builds
			// the whole per-file snapshot under the anacrolix client lock.
			if n, ok := s.NumFiles(h); ok && fileIdx >= 0 && fileIdx < n {
				// Native and external players cannot say whether playback is private,
				// and a mark in the URL would end up in logs and playlists. So opening a
				// stream never asks for the check; the player's own status poll does.
				auto[0].Fetcher.StartTorrent(auto[0].Meta, h, fileIdx, true)
			}
		}
		serveFromStreamer(c, s, h, fileIdx, missing)
	}
}

// serveFromCompletedStore serves a finished download straight from disk. Both
// row shapes are honored: per-file rows point at the file itself; whole-torrent
// rows point at the torrent's directory, so the requested file is located via
// the cached metainfo rel path (no torrent activation, no swarm dependency).
func serveFromCompletedStore(c *gin.Context, store *downloads.Store, s *streamer.Streamer, h metainfo.Hash, fileIdx int) bool {
	if store == nil {
		return false
	}
	userID, _, _ := auth.UserIDFromCtx(c)
	relPath := func() string { return s.FileRelPath(h, fileIdx) }
	path, err := store.GetCompletedPathRelFunc(c.Request.Context(), h.HexString(), fileIdx, relPath, userID)
	if err != nil || path == "" {
		return false
	}
	if st, err := os.Stat(path); err != nil || st.IsDir() {
		return false
	}
	// Same stored-XSS guard as /api/local/file: torrent contents are hostile
	// by default and this endpoint serves them same-origin (JWT in
	// localStorage). HTML/SVG/JS are forced to download instead of rendering.
	lh.SetLocalFileSecurityHeaders(c, path)
	http.ServeFile(c.Writer, c.Request, path)
	return true
}

func serveFromStreamer(c *gin.Context, s *streamer.Streamer, h metainfo.Hash, fileIdx int, missing gin.HandlerFunc) {
	reader, file, err := s.FileReader(h, fileIdx)
	if err != nil {
		respondMissingFile(c, err, missing)
		return
	}
	defer func() { _ = reader.Close() }()
	lh.SetLocalFileSecurityHeaders(c, file.DisplayPath())
	http.ServeContent(c.Writer, c.Request, file.DisplayPath(), time.Time{}, reader)
}

// respondMissingFile answers for a torrent file this node cannot read.
func respondMissingFile(c *gin.Context, err error, missing gin.HandlerFunc) {
	if missing != nil {
		missing(c)
		return
	}
	httpshared.RespondError(c, http.StatusNotFound, err)
}

// StreamPlaylistM3U handles GET /api/stream/playlist/:hash/:file.m3u — returns a
// small M3U playlist file that points back to the stream URL. Used by the "VLC"
// button: browsers download the .m3u, the OS opens it in the registered M3U
// handler (VLC on every desktop and iOS/Android with VLC installed).
//
// This is universally portable, unlike vlc:// or vlc-x-callback:// URL schemes
// which only work on subsets of devices and break on desktop VLC entirely.
func StreamPlaylistM3U(s *streamer.Streamer) gin.HandlerFunc {
	return func(c *gin.Context) {
		h, ok := bindHash(c)
		if !ok {
			return
		}
		fileIdx, ok := bindFileIndex(c, "file")
		if !ok {
			return
		}

		info, err := resolveTorrentInfo(s, c.Request.Context(), h)
		if err != nil {
			httpshared.RespondError(c, http.StatusNotFound, err)
			return
		}
		if fileIdx < 0 || fileIdx >= len(info.Files) {
			httpshared.RespondErrorMessage(c, http.StatusBadRequest, ErrFileIdxOutOfRange)
			return
		}

		streamURL := buildStreamURL(c, h, fileIdx)
		title := info.Files[fileIdx].Path
		if title == "" {
			title = info.Name
		}
		m3u := "#EXTM3U\n" +
			"#EXTINF:-1," + title + "\n" +
			streamURL + "\n"

		filename := m3uFilename(info, fileIdx)
		c.Header(HeaderContentDisp, fmt.Sprintf(`attachment; filename="%s.m3u"`, filename))
		c.Data(http.StatusOK, "audio/x-mpegurl", []byte(m3u))
	}
}

// resolveTorrentInfo returns the TorrentInfo for the given hash. If the torrent
// is not currently active, it attempts a best-effort auto-add using a bare
// magnet so that VLC links survive cache evictions and container restarts.
func resolveTorrentInfo(s *streamer.Streamer, ctx context.Context, h metainfo.Hash) (*streamer.TorrentInfo, error) {
	info, err := s.Get(h)
	if err != nil {
		bareMagnet := MagnetPrefix + h.HexString()
		got, addErr := s.Add(ctx, bareMagnet)
		if addErr != nil {
			return nil, err
		}
		info = got
	}
	return info, nil
}

// buildStreamURL builds the absolute stream URL using the same scheme/host the
// client used to reach us, propagating auth token and optional ?transcode param.
func buildStreamURL(c *gin.Context, h metainfo.Hash, fileIdx int) string {
	scheme := "http"
	if c.Request.TLS != nil || c.Request.Header.Get("X-Forwarded-Proto") == "https" {
		scheme = "https"
	}
	host := c.Request.Host

	token := ""
	if h := c.Request.Header.Get(httpshared.HeaderAuthorization); strings.HasPrefix(h, auth.BearerPrefix) {
		token = strings.TrimPrefix(h, auth.BearerPrefix)
	}
	if token == "" {
		token = c.Query("token")
	}

	path := fmt.Sprintf("/api/stream/%s/%d", h.HexString(), fileIdx)
	if v := c.Query("transcode"); v == "h264" || v == "hevc" {
		path = fmt.Sprintf("/api/stream/transcode/%s/%d?video=%s", h.HexString(), fileIdx, v)
	}

	base := fmt.Sprintf("%s://%s%s", scheme, host, path)
	if token == "" {
		return base
	}
	sep := "?"
	if strings.Contains(base, "?") {
		sep = "&"
	}
	return base + sep + "token=" + token
}

// m3uFilename builds a filesystem-safe filename derived from the playing
// file's basename. Example: "Season 1/S01E01 - Pilot.mkv" → "S01E01 - Pilot".
func m3uFilename(info *streamer.TorrentInfo, fileIdx int) string {
	base := info.Files[fileIdx].Path
	if i := strings.LastIndex(base, "/"); i >= 0 {
		base = base[i+1:]
	}
	if dot := strings.LastIndex(base, "."); dot > 0 {
		base = base[:dot]
	}
	safe := strings.NewReplacer(`"`, "", "\r", "", "\n", "", "\\", "").Replace(base)
	if safe == "" {
		safe = "stream"
	}
	return safe
}
