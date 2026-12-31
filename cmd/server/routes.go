package main

import (
	"context"
	"crypto/subtle"
	"io/fs"
	"log"
	"net/http"
	"os"
	"strings"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/lgldsilva/jackui/internal/ai"
	"github.com/lgldsilva/jackui/internal/auth"
	"github.com/lgldsilva/jackui/internal/downloadpurge"
	"github.com/lgldsilva/jackui/internal/edgeproxy"
	"github.com/lgldsilva/jackui/internal/gluetun"
	"github.com/lgldsilva/jackui/internal/handlers"
	"github.com/lgldsilva/jackui/internal/handlers/chat"
	lh "github.com/lgldsilva/jackui/internal/handlers/local"
	"github.com/lgldsilva/jackui/internal/httpretry"
	"github.com/lgldsilva/jackui/internal/logging"
	"github.com/lgldsilva/jackui/internal/mailer"
	"github.com/lgldsilva/jackui/internal/metrics"
	"github.com/lgldsilva/jackui/internal/middleware"
	"github.com/lgldsilva/jackui/internal/streamer"
	"github.com/lgldsilva/jackui/internal/transmissionrpc"
	"github.com/lgldsilva/jackui/ui"
	"github.com/prometheus/client_golang/prometheus/promhttp"
)

func mustGetDistFS() fs.FS {
	distFS, err := fs.Sub(ui.FS, "dist")
	if err != nil {
		log.Fatalf("Failed to create sub filesystem: %v", err)
	}
	return distFS
}

func spaFallback(distFS fs.FS, fileServer http.Handler) gin.HandlerFunc {
	return func(c *gin.Context) {
		path := c.Request.URL.Path

		if strings.HasPrefix(path, "/api/") {
			c.JSON(http.StatusNotFound, gin.H{"error": "endpoint not found"})
			return
		}

		isHashedAsset := strings.HasPrefix(path, "/assets/") ||
			strings.HasSuffix(path, ".js") || strings.HasSuffix(path, ".css") ||
			strings.HasSuffix(path, ".woff2") || strings.HasSuffix(path, ".woff")

		if isHashedAsset {
			c.Writer.Header().Set("Cache-Control", "public, max-age=31536000, immutable")
		} else {
			c.Writer.Header().Set("Cache-Control", "no-cache, no-store, must-revalidate")
			c.Writer.Header().Set("Pragma", "no-cache")
			c.Writer.Header().Set("Expires", "0")
		}

		f, err := distFS.Open(strings.TrimPrefix(path, "/"))
		if err == nil {
			_ = f.Close()
			fileServer.ServeHTTP(c.Writer, c.Request)
			return
		}

		c.Request.URL.Path = "/"
		fileServer.ServeHTTP(c.Writer, c.Request)
	}
}

// metricsStaticTokenBypass lets a Prometheus scraper authenticate with the
// static JACKUI_METRICS_TOKEN (Bearer header or ?token=) when auth is on.
// On match it serves the metrics and aborts the chain; otherwise it falls
// through to the regular admin-JWT requirement. Constant-time compare.
func metricsStaticTokenBypass(prom gin.HandlerFunc) gin.HandlerFunc {
	static := strings.TrimSpace(os.Getenv("JACKUI_METRICS_TOKEN"))
	return func(c *gin.Context) {
		if static == "" {
			c.Next()
			return
		}
		if subtle.ConstantTimeCompare([]byte(presentedToken(c)), []byte(static)) == 1 {
			prom(c)
			c.Abort()
			return
		}
		c.Next()
	}
}

// peerPortRefreshHandler re-reads gluetun's forwarded port and, if it differs
// from the port the streamer is bound to, signals the graceful restart so
// resolvePeerPort rebinds to the new port on boot. Authenticated by the static
// JACKUI_CONTROL_TOKEN (Bearer header or ?token=), constant-time compared — the
// caller is the VPN port-routing script in the gluetun netns, which can't hold a
// JWT. Disabled (503) when no token is configured; no-op when not behind gluetun.
func peerPortRefreshHandler(ctrlURL string, s *streamer.Streamer, restart chan<- struct{}) gin.HandlerFunc {
	token := strings.TrimSpace(os.Getenv("JACKUI_CONTROL_TOKEN"))
	return func(c *gin.Context) {
		if token == "" {
			c.JSON(http.StatusServiceUnavailable, gin.H{"error": "JACKUI_CONTROL_TOKEN not configured"})
			return
		}
		presented := strings.TrimPrefix(c.GetHeader("Authorization"), "Bearer ")
		if presented == "" || presented == c.GetHeader("Authorization") {
			presented = c.Query("token")
		}
		if subtle.ConstantTimeCompare([]byte(presented), []byte(token)) != 1 {
			c.JSON(http.StatusUnauthorized, gin.H{"error": "unauthorized"})
			return
		}
		if ctrlURL == "" {
			c.JSON(http.StatusOK, gin.H{"changed": false, "reason": "not behind gluetun"})
			return
		}
		ctx, cancel := context.WithTimeout(c.Request.Context(), 6*time.Second)
		defer cancel()
		p, err := gluetun.ForwardedPort(ctx, ctrlURL)
		if err != nil {
			c.JSON(http.StatusBadGateway, gin.H{"error": err.Error()})
			return
		}
		cur := 0
		if s != nil {
			cur = s.ListenPort()
		}
		if p == cur {
			c.JSON(http.StatusOK, gin.H{"changed": false, "port": p})
			return
		}
		select {
		case restart <- struct{}{}:
		default:
		}
		c.JSON(http.StatusOK, gin.H{"changed": true, "from": cur, "to": p})
	}
}

// setupEdge builds the relay to the primary and the read-only guard. It must
// precede route registration: gin only applies middleware to routes added
// after Use.
func setupEdge(router *gin.Engine, deps *appDeps) {
	deps.edgeRelay = mustEdgeRelay(deps.cfg.Node.PrimaryURL)
	var also []string
	if deps.edgeDrive != nil {
		deps.edgeDrive.relay = deps.edgeRelay
		also = []string{"/api/local/playback", "/api/local/play/batch"} // nothing durable
	}
	router.Use(middleware.ReadOnlyGuard(deps.dbProbe.Degraded, also...))
}

func setupRouter(deps *appDeps) *gin.Engine {
	router := gin.New()
	applyTrustedProxies(router, deps.cfg.TrustedProxies)
	// Request id + access log + panic recovery (text or JSON per
	// JACKUI_LOG_FORMAT); see logsetup.go.
	router.Use(httpLogMiddlewares(logging.JSONEnabled())...)
	// Request count/latency per route template (FullPath, never the raw URL).
	router.Use(metrics.HTTPMiddleware())

	router.Use(webProtection(deps)...)
	router.Use(middleware.Gzip())
	if deps.cfg.IsEdge() {
		setupEdge(router, deps)
	}

	router.GET("/healthz", handlers.Health(deps.historyStore, func() bool { return deps.streamSrv != nil }))
	// Public build metadata (commit/build time/version) — checkable without a token.
	router.GET("/status", handlers.BuildInfo(deps.historyStore, deps.cfg.NodeRoleName(), deps.dbProbe.Degraded))
	// Prometheus metrics. With auth enabled the endpoint requires either the
	// static scraper token (JACKUI_METRICS_TOKEN — JWTs expire, scrape configs
	// don't refresh) or an admin JWT; labels could otherwise leak torrent/file
	// names past the auth layer. Without auth it stays open as before.
	promHandler := gin.WrapH(promhttp.Handler())
	if deps.cfg.Auth.Enabled && deps.tokenMgr != nil {
		chain := append([]gin.HandlerFunc{metricsStaticTokenBypass(promHandler), auth.Required(deps.tokenMgr)}, accessGuard(deps)...)
		router.GET("/api/metrics", append(chain, auth.AdminOnly(), promHandler)...)
	} else {
		router.GET("/api/metrics", promHandler)
	}
	// /debug/pprof — OFF by default (JACKUI_PPROF_ENABLED) and never anonymous:
	// static token (JACKUI_PPROF_TOKEN) or admin JWT. See pprof.go.
	registerPprofRoutes(router, deps)

	// Peer-port refresh: lets the gluetun port-forward up-command push an immediate
	// rebind when ProtonVPN rotates the forwarded port (vs waiting for the ~2min
	// watcher poll). Static-token auth (JACKUI_CONTROL_TOKEN) — the caller is a
	// shell script inside the gluetun netns, not a browser, so it can't carry a JWT.
	router.POST("/api/stream/peer-port/refresh", peerPortRefreshHandler(os.Getenv("JACKUI_GLUETUN_CONTROL_URL"), deps.streamSrv, deps.restart))
	chatClient := ai.NewChat(deps.cfg.ChatAI, deps.aiClient)
	router.GET("/api/auth/config", func(c *gin.Context) {
		c.JSON(http.StatusOK, gin.H{
			"enabled":     deps.cfg.Auth.Enabled,
			"chatEnabled": chat.Available(deps.cfg.ChatEnabled, deps.cfg.Auth.Enabled, chatClient),
		})
	})

	// Transmission RPC compatibility — so Sonarr/Radarr/Prowlarr can talk to
	// JackUI as if it were a Transmission daemon. OPT-IN via
	// JACKUI_TRANSMISSION_RPC_ENABLED=1 (default OFF): it is a sensitive RPC
	// surface and, with JACKUI_AUTH_ENABLED off, it would run unauthenticated —
	// enable only on a LAN and/or with auth on. Registers only when
	// streamer/downloads are available.
	if transmissionRPCEnabled() && deps.downloadsStore != nil && deps.streamSrv != nil {
		trpc := transmissionrpc.NewHandler(
			deps.downloadsStore, deps.streamSrv, deps.authStore,
			deps.streamCfg.DataDir, deps.cfg.Stream.DownloadDir,
			deps.cfg.Stream.SharedDir, func() bool { return deps.cfg.DownloadsQueueSnapshot().AutoPromoteArr },
		)
		trpc.SetLockout(deps.loginLockout)
		trpc.SetRateLimitSaver(handlers.RateLimitSaver(deps.cfg, deps.configPath, deps.streamSrv))
		trpc.SetRateLimitReader(handlers.RateLimitBase(deps.cfg))
		trpc.SetRemover(downloadRemoverDep(deps))
		trpc.SetMoves(deps.transferTracker) // nil-safe
		if deps.access != nil {
			trpc.SetAccessCheck(deps.access.RPCAllowed)
		}
		trpc.RegisterRoutes(router)
		log.Printf("Transmission RPC: /transmission/rpc (compat layer for *arr stack)")
	}

	log.Printf("Email (SMTP): %s", emailStatus(deps.mlr))

	// Public: proof is the browser subscription itself (see PushRelease).
	router.POST("/api/auth/push/release", handlers.PushRelease(deps.pushStore))
	if deps.authStore != nil && deps.tokenMgr != nil {
		pub := router.Group("/api/auth")
		pub.POST("/login", handlers.Login(deps.authStore, deps.tokenMgr, deps.loginLockout))
		pub.POST("/refresh", handlers.Refresh(deps.authStore, deps.tokenMgr))
		// Optional so Bearer is parsed when present: Logout must see claims to
		// purge incognito history/library. Without this, logout never cleaned.
		pub.POST("/logout", auth.Optional(deps.tokenMgr), handlers.Logout(deps.authStore, deps.historyStore, deps.libraryStore))
		pub.POST("/register", handlers.Register(deps.authStore, deps.mlr, deps.cfg.BaseURL))
		pub.POST("/verify-email", handlers.VerifyEmail(deps.authStore))
		pub.POST("/forgot", handlers.Forgot(deps.authStore, deps.mlr, deps.cfg.BaseURL))
		pub.POST("/reset", handlers.Reset(deps.authStore))
		registerDevicePublicRoutes(pub, deps)
		pub.POST("/passkey/login/begin", handlers.PasskeyLoginBegin(deps.authStore, deps.waManager))
		pub.POST("/passkey/login/finish", handlers.PasskeyLoginFinish(deps.authStore, deps.tokenMgr, deps.waManager))
		// Google OAuth login (opt-in via JACKUI_OAUTH_*). /providers stays public
		// even when disabled so the SPA can feature-detect the button.
		oauthHandlers := handlers.GoogleOAuth(deps.authStore, deps.tokenMgr, deps.cfg.Auth.OAuth, deps.cfg.BaseURL, auth.DefaultGoogleEndpoints)
		oauthHandlers.Lockout = deps.loginLockout
		pub.GET("/oauth/providers", oauthHandlers.Providers())
		if oauthHandlers.Ready() {
			pub.GET("/oauth/google/start", oauthHandlers.Start())
			pub.GET("/oauth/google/callback", oauthHandlers.Callback())
			pub.POST("/oauth/exchange", oauthHandlers.Exchange())
			log.Printf("Google OAuth: enabled (redirect_url=%s, auto_provision=%v)",
				deps.cfg.Auth.OAuth.RedirectURL, deps.cfg.Auth.OAuth.AutoProvision)
		}
	}

	api := router.Group("/api")
	// Global request-body cap for the JSON API (exemptions: bodyLimitExempt).
	api.Use(middleware.BodyLimit(middleware.DefaultJSONBodyCap, bodyLimitExempt))
	if deps.tokenMgr != nil {
		api.Use(auth.Required(deps.tokenMgr))
		if deps.access != nil {
			api.Use(deps.access.Enforce())
		}
		api.Use(auth.GuestRestrict())
		api.Use(auth.DeviceRestrict())
		if guard := drivePlayback(deps); guard != nil {
			api.Use(guard.Middleware())
		}
	}
	api.Use(middleware.Incognito())
	api.Use(middleware.RevealHidden())
	{
		chatHandler := chat.NewHandler(ai.NewChat(deps.cfg.ChatAI, deps.aiClient), func() bool {
			return deps.cfg.ChatEnabled && deps.cfg.Auth.Enabled
		})
		api.POST("/chat/interpret", middleware.BodyLimit(chat.MaxBodyBytes, nil), chatHandler.Interpret())
		api.GET("/classify", handlers.ClassifyCategory(deps.aiClient))
		api.POST("/diag/log", handlers.ClientLog())
		api.GET("/search", seriesSearchRoute(deps, handlers.Search(deps.jackettClient, deps.historyStore, deps.streamSrv.Favorites(), deps.downloadsStore)))
		api.GET("/search/stream", handlers.SearchSSE(deps.jackettClient, deps.historyStore, deps.streamSrv.Favorites(), deps.downloadsStore))
		api.GET("/indexers", handlers.GetIndexers(deps.jackettClient))
		api.POST("/download", handlers.Download(deps.cfg))
		api.GET("/clients", handlers.GetClients(deps.cfg))
		api.GET("/proxy/torrent", handlers.ProxyTorrentDownload(deps.jackettClient))
		api.GET("/convert/torrent-to-magnet", handlers.ConvertTorrentToMagnet(deps.trustedFetchAddrs))
		api.GET("/convert/magnet-to-torrent", handlers.ConvertMagnetToTorrent(deps.streamSrv))

		adminAPI := registerAdminRoutes(api, deps)
		registerPublicationRoutes(api, adminAPI, deps)
		registerWatchRoutes(api, deps)
		registerCastRoutes(api, adminAPI, deps)

		api.GET("/status", handlers.Status(deps.jackettClient, deps.historyStore))

		registerHistoryRoutes(api, deps)
		registerStreamRoutes(api, adminAPI, deps)
		registerLibraryRoutes(api, deps)
		registerTMDBRoutes(api, deps)
		registerWatchlistRoutes(api, deps)
		registerPlaylistRoutes(api, deps)
		registerSubtitleRoutes(api, deps)
		registerTranscodeRoutes(api)
		registerAuthRoutes(api, deps)
		registerSidecarRoutes(api, deps)
	}
	return router
}

// fileDownloadDeps wires GET /stream/:hash/:file?download=1.
func fileDownloadDeps(deps *appDeps) handlers.FileDownloadDeps {
	d := handlers.FileDownloadDeps{Streamer: deps.streamSrv, Downloads: deps.downloadsStore, Relay: deps.edgeRelay}
	if deps.access != nil {
		d.Exportable = deps.access.ExportAllowed
	}
	return d
}

// accessGuard is the access policy for routes registered outside the /api
// group: once active it narrows the token's profile before AdminOnly runs.
func accessGuard(deps *appDeps) []gin.HandlerFunc {
	if deps == nil || deps.access == nil {
		return nil
	}
	return []gin.HandlerFunc{deps.access.Enforce()}
}

func emailStatus(mlr *mailer.Mailer) string {
	if mlr.Enabled() {
		return "enabled"
	}
	return "disabled — reset/verify/invite links are logged, not emailed"
}

func registerAdminRoutes(api *gin.RouterGroup, deps *appDeps) *gin.RouterGroup {
	adminAPI := api.Group("")
	if deps.tokenMgr != nil {
		adminAPI.Use(auth.AdminOnly())
	}
	adminAPI.GET("/config", handlers.GetConfig(deps.cfg, deps.configPath))
	adminAPI.PUT("/config", handlers.UpdateConfig(deps.cfg, deps.configPath, deps.jackettClient, deps.streamSrv))
	// Node-local, like /stream/settings: an edge serves its own streaming keys
	// and refuses the ones the primary owns (its /downloads/settings is relayed).
	prefs := handlers.NewPreferences(deps.cfg, deps.configPath, deps.streamSrv)
	adminAPI.GET("/preferences", prefs.Get)
	adminAPI.PATCH("/preferences", prefs.Patch)
	adminAPI.GET("/stream/settings", handlers.StreamGetSettings(deps.cfg))
	adminAPI.PUT("/stream/settings", handlers.StreamUpdateSettings(deps.cfg, deps.configPath, deps.streamSrv))
	if !deps.cfg.IsEdge() { // edge: /downloads/* is relayed to the primary
		adminAPI.PUT("/downloads/settings", handlers.DownloadsUpdateSettings(deps.cfg, deps.configPath, func(n int) {
			if deps.streamSrv != nil {
				deps.streamSrv.SetVerifyConcurrency(n)
			}
		}))
	}
	adminAPI.POST("/settings/subtitles", handlers.SubtitlesUpdateSettings(deps.cfg, deps.configPath))
	if deps.edgeDrive != nil {
		// The primary owns the audience of every mount, this node's included.
		adminAPI.GET("/mounts", deps.edgeRelay)
		adminAPI.PUT("/mounts", deps.edgeRelay)
	} else {
		adminAPI.GET("/mounts", handlers.MountsGet(deps.cfg))
		adminAPI.PUT("/mounts", handlers.MountsUpdate(deps.cfg, deps.configPath, deps.localBrowser, deps.edgePublisher.Kick))
	}
	adminAPI.POST("/config/test", handlers.TestJackett(deps.cfg))
	adminAPI.GET("/ai/benchmark", handlers.GetAIBenchmark(deps.aiClient, deps.aiBench, deps.aiBenchRun))
	adminAPI.POST("/ai/benchmark", handlers.RunAIBenchmark(deps.aiClient, deps.aiBench, deps.aiBenchRun))
	adminAPI.POST("/ai/benchmark/cancel", handlers.CancelAIBenchmark(deps.aiBenchRun))
	adminAPI.POST("/ai/benchmark/rerun-incomplete", handlers.RunAIBenchmarkIncomplete(deps.aiClient, deps.aiBench, deps.aiBenchRun))
	adminAPI.PUT("/ai/benchmark/cases", handlers.PutAICases(deps.aiBench))
	adminAPI.PUT("/ai/settings", handlers.PutAICostConfig(deps.aiClient, deps.aiBench))

	if deps.downloadsStore != nil && deps.authStore != nil && !deps.cfg.IsEdge() {
		adminAPI.GET("/downloads/all", handlers.DownloadsListAll(deps.downloadsStore, deps.authStore, deps.streamSrv, deps.localBrowser))
		adminAPI.GET("/downloads/users", handlers.DownloadsUsers(deps.downloadsStore, deps.authStore))
	}
	return adminAPI
}

func registerHistoryRoutes(api *gin.RouterGroup, deps *appDeps) {
	if deps.historyStore == nil {
		return
	}
	api.GET("/history", handlers.GetHistory(deps.historyStore))
	api.GET("/history/results", handlers.GetHistoryResults(deps.historyStore, deps.streamSrv.Favorites(), deps.downloadsStore))
	api.GET("/history/cache", handlers.SearchCache(deps.historyStore, deps.streamSrv.Favorites(), deps.downloadsStore))
	api.DELETE("/history", handlers.DeleteHistory(deps.historyStore))
	api.POST("/history/:id/refresh", handlers.HistoryRefresh(deps.historyStore, deps.jackettClient))
}

func registerStreamRoutes(api, adminAPI *gin.RouterGroup, deps *appDeps) {
	if deps.streamSrv == nil {
		return
	}
	// Reads of the shared swarm stay on `api` (Downloads UI polls active/rate).
	// Global mutations that affect every user are admin-only.
	// GET /stream/cache is admin-only: it lists EVERY cached torrent's name +
	// info hash + isFavorite flag across users — a cross-user surface the UI
	// already gates behind the admin check, so the API must gate it too.
	if !deps.cfg.IsEdge() {
		adminAPI.GET("/downloads/peer-port", peerStatus(os.Getenv("JACKUI_GLUETUN_CONTROL_URL"), deps.streamSrv.ListenPort))
	}
	registerNodeStatus(api, deps)
	adminAPI.GET("/stream/cache", handlers.StreamCacheStats(deps.streamSrv))
	adminAPI.DELETE("/stream/cache", handlers.StreamCacheClear(deps.streamSrv))
	api.GET("/stream/rate", handlers.StreamRateStats(deps.streamSrv))
	api.GET("/stream/active", handlers.StreamActive(deps.streamSrv, activeFilter(deps)))
	adminAPI.POST("/stream/active/pause", handlers.StreamPauseAll(deps.streamSrv))
	adminAPI.POST("/stream/active/resume", handlers.StreamResumeAll(deps.streamSrv))
	api.GET("/stream/limits", handlers.StreamGetLimits(deps.cfg))
	adminAPI.POST("/stream/limits", handlers.StreamSetLimits(deps.cfg, deps.configPath, deps.streamSrv))
	ctl := torrentControlGuard(deps)
	api.POST("/stream/:hash/pause", ctl, handlers.StreamPause(deps.streamSrv))
	api.POST("/stream/:hash/resume", ctl, handlers.StreamResume(deps.streamSrv))
	api.POST("/stream/:hash/priority", ctl, handlers.StreamSetPriority(deps.streamSrv))
	api.POST("/stream/:hash/files/:idx/priority", ctl, handlers.StreamSetFilePriority(deps.streamSrv))
	api.GET("/stream/favorites", handlers.StreamFavorites(deps.streamSrv))
	api.POST("/stream/favorite", handlers.StreamFavorite(deps.streamSrv))
	api.DELETE("/stream/favorite/:name", handlers.StreamUnfavorite(deps.streamSrv))
	// Batch favorites (Perf #9): multi-select move/delete on FavoritesPage.
	api.POST("/stream/favorites/batch/remove", handlers.FavoritesBatchRemove(deps.streamSrv))
	api.POST("/stream/favorites/batch/folder", handlers.FavoritesBatchSetFolder(deps.streamSrv))
	api.GET("/stream/favorites/folders", handlers.FoldersList(deps.streamSrv))
	api.POST("/stream/favorites/folders", handlers.FolderCreate(deps.streamSrv))
	api.PATCH("/stream/favorites/folders/:id", handlers.FolderPatch(deps.streamSrv))
	api.DELETE("/stream/favorites/folders/:id", handlers.FolderDelete(deps.streamSrv))
	api.PATCH("/stream/favorite/:name/folder", handlers.FavoriteMoveToFolder(deps.streamSrv))
	api.POST("/stream/import", handlers.StreamImport(deps.streamSrv))
	api.POST("/stream/add", handlers.StreamAdd(deps.streamSrv, deps.libraryStore))
	api.POST("/stream/add-file", handlers.StreamAddTorrentFile(deps.streamSrv))
	api.GET("/stream/info/:hash", handlers.StreamInfo(deps.streamSrv))
	api.GET("/stream/probe/:hash/:file", handlers.StreamProbe(deps.streamSrv))
	api.GET("/stream/audio/meta/:hash/:file", handlers.StreamAudioMeta(deps.streamSrv))
	api.GET("/stream/subtrack/:hash/:file/:track", handlers.StreamSubtitleExtract(deps.streamSrv))
	api.GET("/stream/playlist/:hash/:file", handlers.StreamPlaylistM3U(deps.streamSrv))
	api.POST("/stream/prefetch/:hash/:file", handlers.StreamPrefetch(deps.streamSrv))
	api.GET("/stream/artwork/:hash/:file", handlers.StreamArtwork(deps.streamSrv))
	api.GET("/stream/metadata/:hash", handlers.StreamMetadata(deps.streamSrv))
	api.POST("/stream/metadata/batch", handlers.StreamMetadataBatch(deps.streamSrv))
	api.POST("/stream/metadata/resolve", seriesRoute(deps, handlers.ResolveStreamFiles(deps.streamSrv, deps.jackettClient)))
	api.GET("/stream/health/:hash", handlers.StreamHealth(deps.streamSrv))
	api.POST("/stream/health/batch", handlers.StreamHealthBatch(deps.streamSrv))
	api.GET("/stream/trackers/:hash", handlers.StreamTrackers(deps.streamSrv, deps.libraryStore))
	api.GET("/stream/thumb/:hash/:file", handlers.StreamThumbnail(deps.streamSrv))
	if !deps.cfg.IsEdge() { // edge relays /stream/art/* (see edgeProxyPaths)
		api.GET("/stream/art/:hash", handlers.StreamArt(deps.streamSrv))
		api.POST("/stream/art/resolve/batch", handlers.ResolveArtBatch(deps.streamSrv, deps.tmdbClient, deps.aiClient, deps.webSearch))
		api.POST("/stream/art/:hash/resolve", handlers.ResolveArt(deps.streamSrv, deps.tmdbClient, deps.aiClient, deps.webSearch))
	}
	api.GET("/stream/:hash/:file", handlers.StreamFileOrDownload(fileDownloadDeps(deps), handlers.StreamFileOr(deps.streamSrv, deps.downloadsStore, deps.edgeRelay, handlers.StreamAutoHook{
		Meta:    deps.subtitleAutoMeta,
		Fetcher: subtitlesAutoDep(deps),
	})))
	api.POST("/stream/:hash/viewer", handlers.StreamViewerOpen(deps.streamSrv))
	api.DELETE("/stream/:hash/viewer", handlers.StreamViewerClose(deps.streamSrv, deps.hlsMgr, subtitlesAutoDep(deps)))
	api.GET("/stream/transcode/:hash/:file", handlers.TranscodeStream(deps.streamSrv, deps.downloadsStore, deps.subtitleClient.CacheDir()))

	// Destructive GLOBAL mutations: dropping a torrent (and its HLS sessions)
	// hits every user of the shared swarm — admin-only, like cache-clear and
	// pause/resume-all. Batch drop BEFORE the singular DELETE so gin does not
	// treat "drop" as a hash.
	adminAPI.POST("/stream/drop/batch", handlers.StreamDropBatch(deps.streamSrv, deps.hlsMgr, deps.downloadsStore))
	adminAPI.DELETE("/stream/:hash", handlers.StreamDrop(deps.streamSrv, deps.hlsMgr, deps.downloadsStore))

	api.GET("/lyrics", handlers.LyricsGet(deps.lyricsClient))
	api.GET("/music/trending", handlers.MusicTrending(deps.musicTrending))
	if deps.cfg.IsEdge() {
		registerEdgeProxyRoutes(api, deps)
	} else {
		api.GET("/events", handlers.EventsStream(deps.eventHub))
		api.GET("/transfers", handlers.TransfersList(deps.transferTracker))
		api.DELETE("/transfers/:id", handlers.TransfersCancel(deps.transferTracker))
		registerLocalRoutes(api, deps)
		registerDownloadRoutes(api, deps)
	}
	registerHLSRoutes(api, adminAPI, deps)
	registerPreviewRoutes(api, deps)
}

// registerPreviewRoutes wires the universal viewer endpoints (archives,
// comics, EPUB) — sources: torrent file (?hash=&idx=) or local mount
// (?mount=&path=). All GET, all under /api/preview/ (whitelisted in
// auth.isMediaPath for the ?token= fallback used by <img>/<iframe>).
func registerPreviewRoutes(api *gin.RouterGroup, deps *appDeps) {
	// LocalHiddenGate is a no-op when the request uses ?hash= (torrent source)
	// instead of ?mount=&path= — only local previews are curtain-gated.
	curtain := lh.LocalHiddenGate(deps.streamSrv)
	gate := curtain
	if deps.edgeRelay != nil {
		if gate = relayMountPreview(deps.edgeRelay); deps.edgeDrive != nil {
			gate = deps.edgeDrive.preview(curtain)
		}
	}
	d := handlers.PreviewDeps{Streamer: deps.streamSrv, Downloads: deps.downloadsStore, Local: deps.localBrowser, Missing: deps.edgeRelay}
	api.GET("/preview/archive", gate, handlers.PreviewArchiveList(d))
	api.GET("/preview/archive/entry", gate, handlers.PreviewArchiveEntry(d))
	api.GET("/preview/comic", gate, handlers.PreviewComicManifest(d))
	api.GET("/preview/comic/page", gate, handlers.PreviewComicPage(d))
	api.GET("/preview/epub", gate, handlers.PreviewEpubManifest(d))
	api.GET("/preview/epub/chapter", gate, handlers.PreviewEpubChapter(d))
	api.GET("/preview/epub/res", gate, handlers.PreviewEpubResource(d))
}

// relayMountPreview replaces the hidden-curtain gate on an edge: a ?mount=
// preview names a file on the primary's disks, so it goes there (and the
// primary applies the curtain); a ?hash= torrent preview stays local while the
// edge can read the file (PreviewDeps.Missing relays the rest).
func relayMountPreview(relay gin.HandlerFunc) gin.HandlerFunc {
	return func(c *gin.Context) {
		if c.Query("mount") != "" {
			relay(c)
			return
		}
		c.Next()
	}
}

func registerLocalRoutes(api *gin.RouterGroup, deps *appDeps) {
	// Hard curtain: any query-based (mount,path) resolution must go through the
	// gate while the easter-egg reveal is closed. JSON-body mutations call
	// AbortIfLocalPathHidden after bind. POST /local/hidden is intentionally
	// ungated so the user can still hide/unhide when the curtain is open.
	gate := lh.LocalHiddenGate(deps.streamSrv)
	api.GET("/local/mounts", lh.LocalMounts(deps.localBrowser))
	api.GET("/local/list", gate, lh.LocalList(deps.localBrowser, deps.streamSrv))
	api.POST("/local/hidden", lh.LocalSetHidden(deps.localBrowser, deps.streamSrv))
	api.GET("/local/hidden", lh.LocalListHidden(deps.streamSrv))
	api.GET("/local/file", gate, lh.LocalFile(deps.localBrowser, deps.localStream, deps.localCache))
	api.GET("/local/transfer-status", gate, lh.LocalTransferStatus(deps.localBrowser, deps.localStream))
	api.POST("/local/cache", gate, lh.LocalCacheStart(deps.localBrowser, deps.localCache))
	api.POST("/local/cache/folder", gate, lh.LocalCacheFolder(deps.localBrowser, deps.localCache, deps.streamSrv))
	api.GET("/local/cache/status", gate, lh.LocalCacheStatus(deps.localBrowser, deps.localCache))
	api.DELETE("/local/cache", gate, lh.LocalCacheDelete(deps.localBrowser, deps.localCache))
	api.GET("/local/thumb", gate, lh.LocalThumb(deps.localBrowser))
	api.GET("/local/transcode", gate, lh.LocalTranscode(deps.localBrowser))
	api.DELETE("/local/file", gate, lh.LocalDelete(deps.localBrowser, deps.downloadsStore, deps.streamSrv))
	api.POST("/local/clean-empty", gate, lh.LocalCleanEmptyDirs(deps.localBrowser))
	api.GET("/local/duplicates", gate, lh.LocalDuplicates(deps.localBrowser, deps.streamSrv))
	api.POST("/local/duplicates/delete", lh.LocalDuplicatesDelete(deps.localBrowser, copyPurger(deps), deps.streamSrv))
	api.POST("/local/promote", lh.LocalPromote(lh.LocalPromoteDeps{
		Browser:    deps.localBrowser,
		AIClient:   deps.aiClient,
		TMDBClient: deps.tmdbClient,
		SharedDir:  deps.cfg.Stream.SharedDir,
		Dests:      deps.promoteDests,
		Downloads:  deps.downloadsStore,
		Streamer:   deps.streamSrv,
		Tracker:    deps.transferTracker,
	}))
	api.POST("/local/promote/preview", lh.LocalPromotePreview(deps.localBrowser, deps.aiClient, deps.tmdbClient, deps.cfg.Stream.SharedDir, deps.promoteDests, deps.streamSrv))
	api.GET("/local/walk", gate, lh.LocalWalk(deps.localBrowser, deps.streamSrv))
	api.POST("/local/move", lh.LocalMoveEntry(deps.localBrowser, deps.downloadsStore, deps.streamSrv, deps.transferTracker))
	api.POST("/local/rename", lh.LocalRename(deps.localBrowser, deps.downloadsStore, deps.streamSrv))
	api.POST("/local/mkdir", lh.LocalMkdir(deps.localBrowser, deps.streamSrv))
	api.PUT("/local/text", lh.LocalWriteText(deps.localBrowser, deps.streamSrv))
	api.POST("/local/lock", lh.LocalSetFolderLock(deps.localBrowser, deps.streamSrv))
	api.POST("/local/upload", gate, trackUploads(deps.uploadTracker), lh.LocalUpload(deps.localBrowser, int64(deps.cfg.External.MaxUploadMB)<<20))
	api.GET("/local/play", gate, lh.LocalPlay(deps.localBrowser, deps.libraryStore, subtitlesAutoDep(deps)))
	api.POST("/local/play/batch", lh.LocalPlayBatch(deps.localBrowser, deps.streamSrv))
	api.GET("/local/audio/meta", gate, lh.LocalAudioMeta(deps.localBrowser, deps.audioMetaStore))
	api.GET("/local/audio/cover", gate, lh.LocalAudioCover(deps.localBrowser, deps.audioMetaStore, deps.webSearch))
	api.GET("/local/probe", gate, lh.LocalProbe(deps.localBrowser))
	api.GET("/local/sidecars", gate, lh.LocalSidecars(deps.localBrowser))
	api.GET("/local/sidecar", gate, lh.LocalSidecarRead(deps.localBrowser))
	api.GET("/local/subtrack", gate, lh.LocalSubtitleExtract(deps.localBrowser, deps.localCache))
	if deps.subtitleClient != nil {
		api.GET("/local/subtitles/auto", gate, lh.LocalSubtitlesAuto(deps.localBrowser, deps.subtitleClient))
	}
	// Auto-subtitle STATUS for a local file: the pseudo-hash rides IN THE PATH
	// (frozen W1 route) and is decoded server-side by the handler. Registered
	// only when the auto pipeline exists; hidden-curtain-gated like the other
	// local (mount,path)-resolution endpoints.
	if deps.subtitlesAuto != nil {
		api.GET("/local/subtitles/auto/:hash/:file", gate, lh.LocalSubtitlesAutoStatus(
			deps.localBrowser, deps.subtitleLinks, deps.subtitleClient, subtitlesAutoDep(deps), deps.cfg))
	}
}

// edgeProxyPaths are the routes an edge relays to the primary: they act on the
// primary's disks (download/promote destinations, local mounts) or on its
// downloads worker and Transfers dock. Local media under /local/* comes from the
// primary's uplink too, except the mounts edgeDrive serves. Per-torrent art is relayed
// too: the shared metadata row stores a path into ONE node's art dir, so letting
// each node resolve and persist its own would overwrite the other's art with a
// file it cannot read.
var edgeProxyPaths = []string{
	"/stream/art/*path",
	"/downloads", "/downloads/*path",
	"/transfers", "/transfers/*path",
	"/events",
	"/promote/*path",
}

func mustEdgeRelay(primaryURL string) gin.HandlerFunc {
	h, err := edgeproxy.New(primaryURL)
	if err != nil {
		log.Fatalf("edge proxy: %v", err)
	}
	return h
}

func registerEdgeProxyRoutes(api *gin.RouterGroup, deps *appDeps) {
	for _, p := range edgeProxyPaths {
		api.Any(p, deps.edgeRelay)
	}
	if deps.edgeDrive == nil {
		api.Any("/local/*path", deps.edgeRelay)
		log.Printf("Edge node: relaying %v and /local/* to %s", edgeProxyPaths, httpretry.HostOnly(deps.cfg.Node.PrimaryURL))
		return
	}
	deps.edgeDrive.own = edgeLocalRouter(deps)
	api.Any("/local/*path", deps.edgeDrive.route)
	log.Printf("Edge node: serving its own libraries; relaying %v and the other local requests to %s", edgeProxyPaths, httpretry.HostOnly(deps.cfg.Node.PrimaryURL))
}

// watchlistKickerDep mirrors downloadRemoverDep: an edge node runs no watchlist
// worker, and a typed-nil *Worker would slip past the handler's `k != nil` guard.
func watchlistKickerDep(deps *appDeps) handlers.WatchlistKicker {
	if deps.watchlistWkr == nil {
		return nil
	}
	return deps.watchlistWkr
}

// downloadRemoverDep returns the worker as the handlers' downloadRemover, or a
// true-nil interface when no worker is running. Returning the typed pointer
// directly would wrap a nil *Worker in a non-nil interface (the classic Go
// typed-nil trap), defeating the handler's nil guard.
func downloadRemoverDep(deps *appDeps) handlers.DownloadRemover {
	if deps.downloadsWkr == nil {
		return nil
	}
	return deps.downloadsWkr
}

// removalStopTimeout leaves the rest of the cleanup budget to the others.
const removalStopTimeout = 5 * time.Second

// downloadRemovals runs the removals that also delete the files.
func downloadRemovals(deps *appDeps) *handlers.Removals {
	var mounts handlers.RemovalMounts
	if b := deps.localBrowser; b != nil {
		mounts.Rule = func(c *gin.Context) downloadpurge.Rule { return lh.NewDeleteRule(c, b, deps.streamSrv, deps.access) }
		mounts.Changed = b.InvalidateAll
	}
	purger, stop := newPurger(deps), make(chan struct{})
	removals := handlers.NewRemovals(purger, mounts)
	go purger.LogLeftovers(stop)
	deps.addCleanup(func() { close(stop); removals.Stop(removalStopTimeout) })
	return removals
}

// copyPurger deletes duplicates; nil without the store that tells what is in use.
func copyPurger(deps *appDeps) *downloadpurge.Purger {
	if deps.downloadsStore == nil {
		return nil
	}
	return newPurger(deps)
}

func newPurger(deps *appDeps) *downloadpurge.Purger {
	cfg := downloadpurge.Config{
		Store: deps.downloadsStore, Streamer: deps.streamSrv, DataDir: deps.streamCfg.DataDir,
		DownloadDir: deps.cfg.Stream.DownloadDir, SharedDir: deps.cfg.Stream.SharedDir,
		PerUser: deps.authStore != nil, Moves: deps.transferTracker, // nil-safe
	}
	if worker := downloadRemoverDep(deps); worker != nil {
		cfg.Remover = worker
	}
	return downloadpurge.New(cfg)
}

// downloadArchiverDep is downloadRemoverDep for the archive handlers (same
// typed-nil trap).
func downloadArchiverDep(deps *appDeps) handlers.DownloadArchiver {
	if downloadRemoverDep(deps) == nil {
		return nil
	}
	return deps.downloadsWkr
}

// subtitlesAutoDep returns the auto-subtitle fetcher as the handlers'
// SubtitleAutoFetcher, or a true-nil interface when the auto pipeline is
// unavailable (same typed-nil-trap reasoning as downloadRemoverDep; the
// handlers' nil guards decide whether hooks run). The narrower local package
// interface accepts the same value (its method set is a subset).
func subtitlesAutoDep(deps *appDeps) handlers.SubtitleAutoFetcher {
	if deps.subtitlesAuto == nil {
		return nil
	}
	return deps.subtitlesAuto
}

// managerFilesDepsOf assembles the manager file listing's sources from the
// live app, nil-guarding each one (a nil store must not become a typed-nil
// interface: the handler's nil checks would never fire).
func managerFilesDepsOf(deps *appDeps) handlers.ManagerFilesDeps {
	favs, meta := handlers.ManagerStreamerSources(deps.streamSrv)
	d := handlers.ManagerFilesDeps{Favorites: favs, Meta: meta, Known: handlers.ManagerKnown(deps.streamSrv),
		Hidden: handlers.ManagerHiddenCurtain(deps.streamSrv, deps.localBrowser, deps.authStore)}
	if deps.downloadsStore != nil {
		d.Downloads = deps.downloadsStore
	}
	if deps.publication != nil && deps.publication.intents != nil {
		d.Intents = deps.publication.intents
		d.Progress = deps.publication.userProgress()
		if deps.publication.registry != nil {
			d.Destinations = deps.publication.registry
		}
	}
	return d
}

func registerDownloadRoutes(api *gin.RouterGroup, deps *appDeps) {
	// The file manager lists the caller's individual files across local
	// downloads, live streams and Drive publications. Mounted before the
	// downloads-store guard: every source is optional and the handler
	// nil-guards them, so the route answers (with the sources it has) even
	// when the queue itself is not wired.
	api.GET("/downloads/manager/files", handlers.ManagerFilesList(managerFilesDepsOf(deps)))
	if deps.downloadsStore == nil {
		return
	}
	api.GET("/downloads", handlers.DownloadsList(deps.downloadsStore, deps.streamSrv, deps.localBrowser, deps.authStore, deps.cfg.Stream.DownloadDir, deps.torrentTotals))
	api.GET("/downloads/seed-goals", handlers.SeedGoals(seedGoalWatch(deps), deps.streamSrv, deps.localBrowser, deps.authStore))
	api.GET("/downloads/filtered", handlers.DownloadsListFiltered(deps.downloadsStore, deps.streamSrv, deps.localBrowser, deps.authStore))
	api.GET("/downloads/trackers", handlers.DownloadsTrackers(deps.downloadsStore))
	api.GET("/downloads/categories", handlers.DownloadsCategories(deps.downloadsStore))
	api.POST("/downloads", handlers.DownloadsCreate(deps.downloadsStore, deps.destinations))
	api.POST("/downloads/batch", handlers.DownloadsBatchCreate(deps.downloadsStore, deps.destinations))
	// Cross-torrent dedup (#23): check which of a torrent's files the user already
	// has (by content) and link to them instead of re-downloading.
	api.POST("/downloads/dedup-check", handlers.DedupCheck(deps.streamSrv, deps.downloadsStore, deps.localBrowser))
	api.POST("/downloads/link", handlers.DedupLink(deps.downloadsStore, deps.localBrowser, deps.streamSrv))
	api.POST("/downloads/lookup", handlers.DownloadsLookup(deps.downloadsStore, deps.streamSrv, deps.localBrowser, deps.authStore))
	api.GET("/downloads/destinations", handlers.DownloadsDestinations(deps.destinations))
	api.GET("/downloads/dest/browse", handlers.DownloadsDestinationBrowse(deps.destinations))
	api.DELETE("/downloads/:id", handlers.DownloadsDelete(deps.downloadsStore, downloadRemoverDep(deps)))
	api.GET("/downloads/:id/details", handlers.DownloadsDetails(deps.downloadsStore, deps.streamSrv, deps.torrentTotals))
	api.GET("/downloads/:id/peers", handlers.DownloadsPeers(deps.downloadsStore, deps.streamSrv))
	api.GET("/downloads/:id/sources", handlers.DownloadsSources(deps.downloadsStore))
	api.POST("/downloads/:id/recheck", handlers.DownloadsRecheck(deps.downloadsStore, deps.streamSrv))
	api.PATCH("/downloads/:id/pause", handlers.DownloadsPause(deps.downloadsStore))
	api.PATCH("/downloads/:id/resume", handlers.DownloadsResume(deps.downloadsStore))
	api.PATCH("/downloads/:id/priority", handlers.DownloadsSetPriority(deps.downloadsStore))
	api.GET("/downloads/settings", handlers.DownloadsGetSettings(deps.cfg))
	api.PATCH("/downloads/pause-all", handlers.DownloadsPauseAll(deps.downloadsStore))
	api.PATCH("/downloads/resume-all", handlers.DownloadsResumeAll(deps.downloadsStore))
	api.PATCH("/downloads/batch/pause", handlers.DownloadsBatchPause(deps.downloadsStore))
	api.PATCH("/downloads/batch/resume", handlers.DownloadsBatchResume(deps.downloadsStore))
	removals := downloadRemovals(deps)
	api.POST("/downloads/batch/delete", handlers.DownloadsBatchDelete(deps.downloadsStore, downloadRemoverDep(deps), removals))
	api.POST("/downloads/removals/preview", handlers.DownloadsRemovalPreview(deps.downloadsStore))
	api.GET("/downloads/removals/:id", removals.Status())
	api.POST("/downloads/batch/stop-seed", handlers.DownloadsBatchStopSeed(deps.downloadsStore, deps.streamSrv, downloadRemoverDep(deps)))
	api.POST("/downloads/batch/archive", handlers.DownloadsBatchArchive(deps.downloadsStore, downloadArchiverDep(deps)))
	api.PUT("/downloads/:id/archive", handlers.DownloadsArchive(deps.downloadsStore, downloadArchiverDep(deps), true))
	api.DELETE("/downloads/:id/archive", handlers.DownloadsArchive(deps.downloadsStore, downloadArchiverDep(deps), false))
	promoteDeps := handlers.PromoteDeps{
		Store:      deps.downloadsStore,
		Streamer:   deps.streamSrv,
		AIClient:   deps.aiClient,
		TMDBClient: deps.tmdbClient,
		SharedDir:  deps.cfg.Stream.SharedDir,
		Dests:      deps.promoteDests,
		Tracker:    deps.transferTracker,
		Pending:    deps.pendingTransfers,
		Cfg:        deps.cfg,
		Hidden:     handlers.ManagerHiddenCurtain(deps.streamSrv, deps.localBrowser, deps.authStore),
		HiddenNow:  handlers.HiddenNow(deps.streamSrv, deps.localBrowser, deps.authStore),
	}
	if deps.access != nil {
		promoteDeps.Allowed = deps.access.TransferAllowed
	}
	api.POST("/downloads/:id/promote", handlers.DownloadsPromote(promoteDeps))
	api.POST("/downloads/promote", handlers.DownloadsPromoteBatch(promoteDeps))
	api.POST("/downloads/promote/preview", handlers.DownloadsPromotePreview(promoteDeps))
	api.GET("/downloads/promote/browse", handlers.DownloadsPromoteBrowse(deps.cfg.Stream.SharedDir, deps.promoteDests))
	api.GET("/promote/destinations", handlers.DownloadsPromoteDests(deps.cfg.Stream.SharedDir, deps.promoteDests))
	if deps.streamSrv != nil {
		api.POST("/downloads/:id/start-seed", handlers.DownloadsStartSeed(deps.downloadsStore, deps.streamSrv))
	}
	api.POST("/downloads/:id/stop-seed", handlers.DownloadsStopSeed(deps.downloadsStore, deps.streamSrv, downloadRemoverDep(deps)))
}

func registerHLSRoutes(api, adminAPI *gin.RouterGroup, deps *appDeps) {
	if deps.hlsMgr == nil {
		return
	}
	api.POST("/stream/playback", handlers.PlaybackControl(deps.hlsMgr))
	api.GET("/stream/hls/:hash/:file/index.m3u8", handlers.StreamHLSMaster(deps.streamSrv, deps.hlsMgr, deps.downloadsStore, deps.cfg))
	// ABR ladder variants (HLS master, Phase 2). `v` is a static segment →
	// coexists with the `:seg` wildcard at the same level (gin evaluates statics
	// before the wildcard); `:variant` sits under the static node, no collision
	// with `:seg`.
	api.GET("/stream/hls/:hash/:file/v/:variant/index.m3u8", handlers.StreamHLSVariant(deps.streamSrv, deps.hlsMgr, deps.downloadsStore))
	api.GET("/stream/hls/:hash/:file/v/:variant/:seg", handlers.StreamHLSSegment(deps.streamSrv, deps.hlsMgr, deps.downloadsStore))
	// Alternative audio renditions (EXT-X-MEDIA TYPE=AUDIO, HLS Phase 2 M2b).
	// `a` is a static segment (coexists with `v` and the `:seg` wildcard); the
	// segment reuses StreamHLSSegment (the -ao{track} key comes from hlsSessionKeyFromReq).
	api.GET("/stream/hls/:hash/:file/a/:track/index.m3u8", handlers.StreamHLSAudio(deps.streamSrv, deps.hlsMgr, deps.downloadsStore))
	api.GET("/stream/hls/:hash/:file/a/:track/:seg", handlers.StreamHLSSegment(deps.streamSrv, deps.hlsMgr, deps.downloadsStore))
	// WebVTT subtitle renditions (EXT-X-MEDIA TYPE=SUBTITLES). The mini-playlist
	// references the existing /stream/subtrack endpoint (ExtractSubtitle → VTT).
	api.GET("/stream/hls/:hash/:file/sub/:track/index.m3u8", handlers.StreamHLSSubtitle(deps.streamSrv, deps.hlsMgr, deps.downloadsStore))
	api.GET("/stream/hls/:hash/:file/:seg", handlers.StreamHLSSegment(deps.streamSrv, deps.hlsMgr, deps.downloadsStore))
	if !deps.cfg.IsEdge() { // an edge registers its own in registerEdgeProxyRoutes
		registerLocalHLSRoutes(api, deps)
	}
	adminAPI.GET("/transcode/active", handlers.TranscodeActive(deps.hlsMgr))
	adminAPI.DELETE("/transcode/active/:key", handlers.TranscodeKill(deps.hlsMgr))
}

func registerLocalHLSRoutes(api *gin.RouterGroup, deps *appDeps) {
	if deps.hlsMgr == nil {
		return
	}
	gate := lh.LocalHiddenGate(deps.streamSrv)
	api.POST("/local/playback", handlers.PlaybackControl(deps.hlsMgr))
	api.GET("/local/hls/index.m3u8", gate, lh.LocalHLSMaster(deps.localBrowser, deps.hlsMgr, deps.localStream, deps.localCache))
	api.GET("/local/hls/seg", gate, lh.LocalHLSSegment(deps.localBrowser, deps.hlsMgr))
}

func registerTMDBRoutes(api *gin.RouterGroup, deps *appDeps) {
	// TMDB enrichment — optional poster + overview per torrent title
	api.GET("/tmdb/match", handlers.TmdbMatch(deps.tmdbClient))
	api.POST("/tmdb/match/batch", handlers.TmdbMatchBatch(deps.tmdbClient))
	api.GET("/tmdb/trending", handlers.TmdbTrending(deps.tmdbClient))
	api.GET("/tmdb/genres", handlers.TmdbGenres(deps.tmdbClient))
	api.GET("/tmdb/videos", handlers.TmdbVideos(deps.tmdbClient))
	api.GET("/tmdb/search/tv", seriesRoute(deps, handlers.TmdbSearchSeries(deps.tmdbClient.SearchSeries)))
	api.GET("/tmdb/tv/:id/episodes", seriesRoute(deps, handlers.TmdbEpisodes(deps.tmdbClient.ReleasedEpisodes)))
	// Catalog candidates of the chat: the title goes in a body, not in the URL.
	catalog := chat.NewCatalogLimiter()
	api.POST("/tmdb/titles", middleware.BodyLimit(handlers.MaxTmdbTitlesBody, nil), handlers.TmdbTitles(deps.tmdbClient.Titles, catalog))
	api.GET("/tmdb/titles/:kind/:id/imdb", handlers.TmdbImdbID(deps.tmdbClient.ImdbID, catalog))
}

func registerLibraryRoutes(api *gin.RouterGroup, deps *appDeps) {
	if deps.libraryStore == nil {
		return
	}
	api.GET("/library", handlers.LibraryList(deps.libraryStore, deps.streamSrv))
	// Hash-keyed progress upsert for native clients (issue #201). Static path
	// BEFORE /library/:id so "progress" is never parsed as an ID.
	api.PUT("/library/progress", handlers.LibraryProgress(deps.libraryStore))
	// Static path must be registered before /library/:id so "hash" is not parsed as an id.
	api.GET("/library/hash/:hash", handlers.LibraryGetByHash(deps.libraryStore, deps.streamSrv))
	// Personalized recommendations derived from the watched library (additive).
	// streamSrv lets the generator drop hidden-folder titles from the seed.
	api.GET("/recommendations", handlers.Recommendations(deps.libraryStore, deps.streamSrv, deps.tmdbClient))
	// Persist a per-user dismissal so an ignored recommendation never returns.
	api.POST("/recommendations/dismiss", handlers.DismissRecommendation(deps.libraryStore))
	// Personal usage statistics (live aggregation; nil stores contribute zeroes).
	api.GET("/stats", handlers.Stats(deps.libraryStore, deps.downloadsStore, deps.historyStore, deps.watchlistStore))
	api.GET(routeLibraryID, handlers.LibraryGet(deps.libraryStore, deps.streamSrv))
	api.PATCH(routeLibraryID, handlers.LibraryUpdateResume(deps.libraryStore))
	api.DELETE(routeLibraryID, handlers.LibraryDelete(deps.libraryStore))
	api.DELETE("/library", handlers.LibraryDeleteAll(deps.libraryStore))
}

func registerWatchlistRoutes(api *gin.RouterGroup, deps *appDeps) {
	// Web Push + in-app notification feed. Handlers tolerate nil stores (503 /
	// empty feed), so these are registered unconditionally.
	api.GET("/push/vapid", handlers.PushVapidKey(deps.pushSender))
	api.GET("/push/mine", handlers.PushMine(deps.pushStore))
	api.POST("/push/subscribe", handlers.PushSubscribe(deps.pushStore))
	api.POST("/push/unsubscribe", handlers.PushUnsubscribe(deps.pushStore))
	api.GET("/notifications", handlers.NotificationsList(deps.pushStore))
	api.POST("/notifications/read", handlers.NotificationsMarkRead(deps.pushStore))

	if deps.watchlistStore == nil {
		return
	}
	api.GET("/watchlists", handlers.WatchlistList(deps.watchlistStore))
	api.POST("/watchlists", handlers.WatchlistCreate(deps.watchlistStore, watchlistKickerDep(deps)))
	api.PUT("/watchlists/:id", handlers.WatchlistUpdate(deps.watchlistStore, watchlistKickerDep(deps)))
	api.DELETE("/watchlists/:id", handlers.WatchlistDelete(deps.watchlistStore))
	api.GET("/watchlists/:id/hits", handlers.WatchlistHits(deps.watchlistStore))
	// Free-text → schedule via the AI chain (nil aiClient → 503 inside).
	api.POST("/watchlists/schedule/parse", handlers.WatchlistScheduleParse(deps.aiClient))
}

func registerPlaylistRoutes(api *gin.RouterGroup, deps *appDeps) {
	if deps.playlistsStore == nil {
		return
	}
	api.GET("/playlists", handlers.PlaylistsList(deps.playlistsStore))
	api.POST("/playlists", handlers.PlaylistsCreate(deps.playlistsStore))
	api.GET(routePlaylistID, handlers.PlaylistsGet(deps.playlistsStore))
	api.PATCH(routePlaylistID, handlers.PlaylistsUpdate(deps.playlistsStore))
	api.DELETE(routePlaylistID, handlers.PlaylistsDelete(deps.playlistsStore))
	api.POST("/playlists/:id/items", handlers.PlaylistsAddItem(deps.playlistsStore))
	api.DELETE("/playlists/:id/items/:itemId", handlers.PlaylistsRemoveItem(deps.playlistsStore))
	api.PATCH("/playlists/:id/items/:itemId", handlers.PlaylistsReorderItem(deps.playlistsStore))
}

func registerSidecarRoutes(api *gin.RouterGroup, deps *appDeps) {
	if deps.streamSrv == nil {
		return
	}
	api.GET("/stream/sidecars/:hash/:file", handlers.StreamSidecars(deps.streamSrv))
	api.GET("/stream/sidecar/:hash/:file", handlers.StreamSidecarRead(deps.streamSrv))
}

func registerSubtitleRoutes(api *gin.RouterGroup, deps *appDeps) {
	// Subtitle settings READ lives in the api group; the WRITE (POST) is
	// AdminOnly in registerAdminRoutes — same read/write split as the other
	// settings routes.
	api.GET("/settings/subtitles", handlers.SubtitlesGetSettings(deps.cfg))
	api.GET("/subtitles/search", handlers.SubtitlesSearch(deps.subtitleClient, deps.cfg))
	api.POST("/subtitles/check", handlers.SubtitlesCheck(deps.subtitleClient))
	api.GET("/subtitles/download/:fileId", handlers.SubtitlesDownload(deps.subtitleClient))
	api.GET("/subtitles/enabled", func(c *gin.Context) {
		c.JSON(http.StatusOK, gin.H{"enabled": deps.subtitleClient.Enabled()})
	})
	if deps.streamSrv != nil {
		api.GET("/subtitles/auto/:hash/:file", handlers.SubtitlesAuto(deps.streamSrv, deps.subtitleClient))
	}
	// Auto-subtitle STATUS for a torrent file (the W1 poller endpoint; the
	// search-style /subtitles/auto above stays the manual flow). Same shape as
	// the local status route; the fetcher dep decides kicks.
	if deps.streamSrv != nil && deps.subtitlesAuto != nil {
		api.GET("/stream/:hash/:file/subtitles/auto", handlers.SubtitlesAutoStatus(
			deps.streamSrv, deps.subtitleAutoMeta, deps.subtitleLinks, deps.subtitleClient,
			subtitlesAutoDep(deps), deps.cfg))
	}
}

func registerTranscodeRoutes(api *gin.RouterGroup) {
	api.GET("/transcode/capabilities", handlers.TranscodeCapabilities)
}

func registerAuthRoutes(api *gin.RouterGroup, deps *appDeps) {
	if deps.authStore == nil {
		return
	}
	api.GET("/auth/me", handlers.Me(deps.authStore))
	api.POST("/auth/password", handlers.ChangePassword(deps.authStore))
	api.POST("/auth/email", handlers.ChangeEmail(deps.authStore, deps.mlr, deps.cfg.BaseURL))
	api.POST("/auth/mfa/enroll", handlers.MFAEnrollStart(deps.authStore))
	api.POST("/auth/mfa/verify", handlers.MFAEnrollVerify(deps.authStore))
	api.POST("/auth/mfa/disable", handlers.MFADisable(deps.authStore))
	api.GET("/auth/mfa/backup-codes", handlers.MFABackupCodesStatus(deps.authStore))
	api.POST("/auth/mfa/backup-codes/regenerate", handlers.MFABackupCodesRegenerate(deps.authStore))
	api.POST("/auth/media-token", handlers.MediaToken(deps.authStore, deps.tokenMgr))
	api.POST("/auth/sessions", handlers.ListSessions(deps.authStore))
	api.POST("/auth/sessions/revoke-others", handlers.RevokeOtherSessions(deps.authStore))
	api.DELETE("/auth/sessions/:id", handlers.RevokeSession(deps.authStore))
	api.GET("/auth/passkey", handlers.PasskeyList(deps.authStore))
	api.POST("/auth/passkey/register/begin", handlers.PasskeyRegisterBegin(deps.authStore, deps.waManager))
	api.POST("/auth/passkey/register/finish", handlers.PasskeyRegisterFinish(deps.authStore, deps.waManager))
	api.DELETE("/auth/passkey/:id", handlers.PasskeyDelete(deps.authStore))
	registerDeviceRoutes(api, deps)
	api.POST("/user/ntfy-topic", handlers.SetNtfyTopic(deps.authStore))
	api.POST("/user/notify-test", handlers.NotifyTest(deps.cfg, deps.authStore))
	// Incognito session management
	api.DELETE("/user/incognito", handlers.ClearIncognito(deps.historyStore, deps.libraryStore))
	api.POST("/user/incognito/heartbeat", handlers.IncognitoHeartbeat())

	if deps.access != nil {
		adminOnly := api.Group("")
		adminOnly.Use(auth.AdminOnly())
		if deps.edgeRelay != nil {
			deps.access.RegisterEdge(api, adminOnly, deps.edgeRelay)
		} else {
			deps.access.Register(api, adminOnly)
		}
	}
	adminGroup := api.Group("/auth/users")
	adminGroup.Use(auth.AdminOnly())
	adminGroup.GET("", handlers.ListUsers(deps.authStore))
	adminGroup.POST("", handlers.CreateUser(deps.authStore))
	adminGroup.DELETE("/:id", handlers.DeleteUser(deps.authStore, deps.streamSrv.ApplyAllTorrentLimits))
	adminGroup.PATCH("/:id/status", handlers.SetUserStatus(deps.authStore))
	adminGroup.POST("/invite", handlers.Invite(deps.authStore, deps.mlr, deps.cfg.BaseURL))
	adminGroup.POST("/:id/reset-password", handlers.AdminResetPassword(deps.authStore, deps.mlr, deps.cfg.BaseURL))
	adminGroup.GET("/:id/sessions", handlers.AdminListUserSessions(deps.authStore))
	adminGroup.DELETE("/:id/sessions", handlers.AdminRevokeUserSessions(deps.authStore))
	adminGroup.DELETE("/:id/sessions/:sid", handlers.AdminRevokeUserSession(deps.authStore))
}

// torrentControlGuard scopes the per-hash swarm controls to the torrent's
// owners (see handlers.TorrentControlGuard). Auth disabled → no-op, matching
// how adminAPI is only gated when a token manager exists.
func torrentControlGuard(deps *appDeps) gin.HandlerFunc {
	if deps.tokenMgr == nil {
		return func(c *gin.Context) { c.Next() }
	}
	a := handlers.TorrentControlAuthz{Downloads: deps.downloadsStore, Viewers: deps.streamSrv}
	if deps.libraryStore != nil { // a typed-nil *library.Store would panic
		a.Library = deps.libraryStore
	}
	return handlers.TorrentControlGuard(a)
}

// bodyLimitExempt lists the upload routes that opt out of the global JSON
// body cap and bound their bodies themselves: /api/local/upload
// (cfg.External.MaxUploadMB); /api/stream/add-file and /api/stream/import take
// .torrent files that legitimately exceed 2MB (internal/torrentcap; import
// re-applies the JSON cap to a JSON body), and so does
// /api/publication/packs/:hash/torrent. Stream/preview/HLS routes are
// GET-only (no request body), so the cap doesn't touch them.
func bodyLimitExempt(path string) bool {
	switch path {
	case "/api/local/upload", "/api/stream/add-file", "/api/stream/import":
		return true
	}
	hash, isPack := strings.CutPrefix(path, "/api/publication/packs/")
	hash, isTorrent := strings.CutSuffix(hash, "/torrent")
	return isPack && isTorrent && !strings.Contains(hash, "/")
}
