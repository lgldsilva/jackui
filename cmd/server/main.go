package main

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"log"
	"log/slog"
	"math"
	"net/http"
	"os"
	"os/signal"
	"path/filepath"
	"runtime/debug"
	"strconv"
	"strings"
	"syscall"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/lgldsilva/jackui/internal/access"
	"github.com/lgldsilva/jackui/internal/ai"
	"github.com/lgldsilva/jackui/internal/audiometa"
	"github.com/lgldsilva/jackui/internal/auth"
	"github.com/lgldsilva/jackui/internal/config"
	appdb "github.com/lgldsilva/jackui/internal/db"
	"github.com/lgldsilva/jackui/internal/downloads"
	"github.com/lgldsilva/jackui/internal/driveplayback"
	"github.com/lgldsilva/jackui/internal/edgelibrary"
	"github.com/lgldsilva/jackui/internal/events"
	"github.com/lgldsilva/jackui/internal/handlers"
	"github.com/lgldsilva/jackui/internal/handlers/httpshared"
	lh "github.com/lgldsilva/jackui/internal/handlers/local"
	"github.com/lgldsilva/jackui/internal/history"
	"github.com/lgldsilva/jackui/internal/imagesearch"
	"github.com/lgldsilva/jackui/internal/jackett"
	"github.com/lgldsilva/jackui/internal/library"
	"github.com/lgldsilva/jackui/internal/local"
	"github.com/lgldsilva/jackui/internal/localcache"
	"github.com/lgldsilva/jackui/internal/localstream"
	"github.com/lgldsilva/jackui/internal/lyrics"
	"github.com/lgldsilva/jackui/internal/mailer"
	jackuimdns "github.com/lgldsilva/jackui/internal/mdns"
	"github.com/lgldsilva/jackui/internal/metrics"
	"github.com/lgldsilva/jackui/internal/musictrending"
	"github.com/lgldsilva/jackui/internal/playlists"
	"github.com/lgldsilva/jackui/internal/privateroots"
	"github.com/lgldsilva/jackui/internal/push"
	"github.com/lgldsilva/jackui/internal/streamer"
	"github.com/lgldsilva/jackui/internal/subtitles"
	"github.com/lgldsilva/jackui/internal/tmdb"
	"github.com/lgldsilva/jackui/internal/transcode"
	"github.com/lgldsilva/jackui/internal/transfer"
	"github.com/lgldsilva/jackui/internal/watchlist"
)

const (
	routeLibraryID  = "/library/:id"
	routePlaylistID = "/playlists/:id"
)

// instanceLockName is the lockfile (inside DataDir) backing the single-instance
// guard. It carries no data — only the flock matters.
const instanceLockName = ".jackui.lock"

// acquireInstanceLock takes an exclusive non-blocking flock on a lockfile
// inside dataDir, so a second jackui process pointed at the same DataDir fails
// fast instead of corrupting the anacrolix bolt DB / piece storage (neither is
// multi-process safe). Returns (nil, nil) for an empty dataDir — nothing to
// protect (tests/CI configs without a DataDir). The lock lives as long as the
// returned file stays open; closing it (or process exit) releases it.
// startDiscovery wires the optional LAN discovery (_jackui._tcp, issue #201
// item 6): opt-in via JACKUI_MDNS=1 — prod runs in gluetun's netns where
// multicast cannot reach the LAN, so off by default and never blocking
// startup/shutdown. Extracted from main so the wiring is unit-testable.
func startDiscovery(deps *appDeps) {
	stopMDNS := jackuimdns.Announce("jackui", deps.cfg.Port,
		jackuimdns.BaseURLForAnnounce(deps.cfg.BaseURL, deps.cfg.Port))
	deps.addCleanup(stopMDNS)
}

func acquireInstanceLock(dataDir string) (*os.File, error) {
	if dataDir == "" {
		return nil, nil
	}
	// #nosec G301 -- data dir; 0755 intentional so media tools can traverse it
	if err := os.MkdirAll(dataDir, 0o755); err != nil {
		return nil, fmt.Errorf("create data dir: %w", err)
	}
	// #nosec G304 -- path derived from the configured DataDir
	f, err := os.OpenFile(filepath.Join(dataDir, instanceLockName), os.O_CREATE|os.O_RDWR, 0o600)
	if err != nil {
		return nil, fmt.Errorf("open instance lock: %w", err)
	}
	if err := syscall.Flock(int(f.Fd()), syscall.LOCK_EX|syscall.LOCK_NB); err != nil {
		_ = f.Close()
		return nil, fmt.Errorf("another jackui instance is running on this DataDir (%s): %w", dataDir, err)
	}
	return f, nil
}

type appDeps struct {
	cfg            *config.Config
	configPath     string
	db             *sql.DB                // shared PostgreSQL pool (all stores)
	dbProbe        *appdb.ReadOnlyProbe   // edge only: pool fell back to a read-only standby
	edgeRelay      gin.HandlerFunc        // edge only: reverse proxy to the primary
	edgeDrive      *edgeDrive             // edge only, opt-in: serves its own mounts
	edgePublisher  *edgelibrary.Publisher // primary only
	jackettClient  *jackett.Client
	localBrowser   *local.Browser
	historyStore   *history.Store
	streamSrv      *streamer.Streamer
	streamCfg      streamer.Config
	libraryStore   *library.Store
	audioMetaStore *audiometa.Store
	lyricsClient   *lyrics.Client
	musicTrending  *musictrending.Client
	playlistsStore *playlists.Store
	downloadsStore *downloads.Store
	downloadsWkr   *downloads.Worker
	torrentTotals  handlers.TorrentTotals // nil without a streamer
	tmdbClient     *tmdb.Client
	aiClient       *ai.Client
	aiBench        *ai.BenchmarkStore
	aiBenchRun     *handlers.BenchmarkRunTracker
	webSearch      *imagesearch.Chain
	watchlistStore *watchlist.Store
	watchlistWkr   *watchlist.Worker
	pushStore      *push.Store
	pushSender     *push.Sender
	subtitleClient *subtitles.Client
	// Auto-subtitle pipeline (constructed in wiring.go initSubtitlesAuto; nil
	// when the streamer/DB pool are unavailable — handlers nil-guard it).
	subtitlesAuto    *subtitles.AutoFetcher
	subtitleLinks    *subtitles.LinksStore
	subtitleAutoMeta subtitles.TorrentMeta
	authStore        *auth.Store
	access           *access.Service      // nil when auth is off; see internal/access
	drivePlayback    *driveplayback.Guard // set by setupRouter; nil when auth is off
	tokenMgr         *auth.TokenManager
	waManager        *auth.WAManager
	loginLockout     *auth.Lockout
	deviceFlow       *auth.DeviceFlow
	deviceLockout    *auth.Lockout
	mlr              *mailer.Mailer
	promoteDests     []httpshared.PromoteDest
	destinations     *handlers.DestinationService
	hlsMgr           *transcode.HLSSessionManager
	localStream      *localstream.Registry
	localCache       *localcache.Cache
	transferTracker  *transfer.Tracker
	uploadTracker    *uploadTracker  // in-flight local uploads, drained on shutdown (T1.7)
	pendingTransfers *transfer.Store // persisted move/promote intents → resumed on boot
	eventHub         *events.Hub
	// restart is signalled by the gluetun forwarded-port watcher when the VPN
	// port changes. main's select drains it and runs the SAME graceful shutdown
	// as a SIGTERM (instead of os.Exit, which skipped every cleanup), then the
	// process exits and `restart: unless-stopped` recreates us to rebind.
	restart chan struct{}
	// publication is the experimental Drive publication pipeline; nil unless
	// JACKUI_PUBLICATION_ENABLED on an authenticated primary.
	publication *publicationApp
	cast        *castApp // nil unless JACKUI_CAST_ENABLED on an authenticated primary
	cleanup     []func()
}

func (d *appDeps) addCleanup(fn func()) {
	d.cleanup = append(d.cleanup, fn)
}

// cleanupHardDeadline bounds graceful cleanup. The cleanups (anacrolix client
// Close → Drop each torrent + DHT, store Close, worker Stop) normally finish in
// a few seconds, but a torrent/DHT teardown can BLOCK indefinitely when the VPN
// network is down (the "error announcing to DHT: nothing resolved" flood). When
// that happened mid-shutdown the process hung forever — HTTP already down (502),
// but never exited, so `restart: unless-stopped` never recreated it. Bounding it
// + forcing os.Exit lets Docker recycle into a fresh, working instance; the next
// boot reconciles state (RescueStuckMoving, resumeSeeding, piece verify).
const (
	cleanupHardDeadline = 20 * time.Second
	httpDrainTimeout    = 5 * time.Second
	// uploadDrainTimeout bounds how long shutdown waits for in-flight local
	// uploads after the short general HTTP drain expires, before Close()
	// cuts them (T1.7). The budget below sums every sequential window.
	uploadDrainTimeout   = 20 * time.Second
	transferDrainTimeout = 20 * time.Second
	shutdownMargin       = 5 * time.Second
)

func shutdownBudget() time.Duration {
	return httpDrainTimeout + uploadDrainTimeout + transferDrainTimeout + cleanupHardDeadline + shutdownMargin
}

func (d *appDeps) runCleanup() {
	done := make(chan struct{})
	go func() {
		for i := len(d.cleanup) - 1; i >= 0; i-- {
			d.cleanup[i]()
		}
		close(done)
	}()
	select {
	case <-done:
	case <-time.After(cleanupHardDeadline):
		log.Printf("cleanup exceeded %s (anacrolix/DHT stuck, network down?) — forcing exit; the next boot reconciles", cleanupHardDeadline)
		os.Exit(0)
	}
}

// setSoftMemoryLimit applies a soft heap limit to the garbage collector
// (runtime/debug.SetMemoryLimit) from JACKUI_GOMEMLIMIT. On small hosts
// (Raspberry Pi, containers with a RAM ceiling) the default GC only reacts to
// the GOGC ratio and can let the heap grow until the OOM-killer steps in; the
// soft limit makes the GC intensify before the ceiling. Accepted formats: "off"
// (disables), integer bytes ("536870912") or a binary suffix KiB/MiB/GiB
// ("512MiB"). Empty/invalid = Go default behaviour.
func setSoftMemoryLimit(v string) {
	v = strings.TrimSpace(v)
	if v == "" {
		return
	}
	if strings.EqualFold(v, "off") {
		debug.SetMemoryLimit(-1)
		slog.Info("JACKUI_GOMEMLIMIT=off — soft limit disabled")
		return
	}
	limit, ok := parseMemLimit(v)
	if !ok {
		slog.Warn("JACKUI_GOMEMLIMIT invalid — ignored", "value", v,
			"expected", "integer bytes or a KiB/MiB/GiB suffix")
		return
	}
	prev := debug.SetMemoryLimit(limit)
	if prev == math.MaxInt64 {
		slog.Info("soft memory limit aplicado", "limit", limit)
	} else {
		slog.Info("soft memory limit updated", "limit", limit, "previous", prev)
	}
}

func parseMemLimit(s string) (int64, bool) {
	lower := strings.ToLower(s)
	units := []struct {
		suffix string
		mult   int64
	}{
		{"kib", 1 << 10}, {"mib", 1 << 20}, {"gib", 1 << 30},
		{"k", 1 << 10}, {"m", 1 << 20}, {"g", 1 << 30},
	}
	for _, u := range units {
		if strings.HasSuffix(lower, u.suffix) {
			n, err := strconv.ParseInt(strings.TrimSuffix(lower, u.suffix), 10, 64)
			if err != nil || n <= 0 {
				return 0, false
			}
			return n * u.mult, true
		}
	}
	n, err := strconv.ParseInt(lower, 10, 64)
	if err != nil || n <= 0 {
		return 0, false
	}
	return n, true
}

func main() {
	// Runs every 30s under Docker: keep it ahead of any logger/runtime setup.
	if handledHealthcheck() {
		return
	}
	setupLogger()
	setSoftMemoryLimit(os.Getenv("JACKUI_GOMEMLIMIT"))
	// Must run before loadConfig, which treats os.Args[1] as the config path.
	if err := removedSubcommand(os.Args[1:]); err != nil {
		log.Fatal(err)
	}
	deps := bootstrapApp()
	defer deps.runCleanup()

	gin.SetMode(gin.ReleaseMode)
	router := setupRouter(deps)
	startDrivePlayback(deps)
	startSeedGoals(deps) // setupRouter installs the private-copy guard.
	distFS := mustGetDistFS()
	router.NoRoute(spaFallback(distFS, http.FileServer(http.FS(distFS))))

	addr := fmt.Sprintf(":%d", deps.cfg.Port)
	log.Printf("JackUI starting on http://localhost%s", addr)
	startDiscovery(deps)
	// ReadHeaderTimeout bounds how long a client may take to send request
	// headers — without it a slow-loris connection can hold a goroutine open
	// indefinitely (gosec G112). MaxHeaderBytes caps header size (default 1MB
	// made explicit). IdleTimeout recycles keep-alive connections gone silent.
	// ReadTimeout/WriteTimeout deliberately stay 0: media streaming, SSE and
	// long transcode responses legitimately run for minutes.
	// WithAPIv1Alias serves the /api/v1 prefix native clients pin (issue #201).
	srv := &http.Server{
		Addr:              addr,
		Handler:           WithAPIv1Alias(router),
		ReadHeaderTimeout: 30 * time.Second,
		IdleTimeout:       90 * time.Second,
		MaxHeaderBytes:    1 << 20,
	}
	serveUntilShutdown(deps, srv)
}

// removedSubcommand rejects the old `jackui migrate-auth` subcommand with a
// pointer to its new home, instead of loading "migrate-auth" as a config path.
func removedSubcommand(args []string) error {
	if len(args) > 0 && args[0] == "migrate-auth" {
		return errors.New("migrate-auth is no longer part of the server binary; " +
			"build and run the standalone command: go run ./cmd/migrate-auth --from <auth.db> --to <DSN>")
	}
	return nil
}

// bootstrapApp wires config, stores, workers and destinations.
func bootstrapApp() *appDeps {
	deps := &appDeps{}
	deps.cfg, deps.configPath = loadConfig()
	log.Printf("Node role: %s", deps.cfg.NodeRoleName())
	// Single-instance guard: two processes on one DataDir would race on the
	// anacrolix bolt DB and piece storage. Fail fast; the running instance wins.
	lock, err := acquireInstanceLock(deps.cfg.Stream.DataDir)
	if err != nil {
		log.Fatalf("%v", err)
	}
	if lock != nil {
		deps.addCleanup(func() { _ = lock.Close() }) // releases the flock
	}
	if err := config.CheckWritable(deps.configPath); err != nil {
		log.Printf("WARNING: config %s is not writable (%v) — changes from Settings/Mounts will not persist; fix the owner/permissions on the host for the container uid", deps.configPath, err)
	}
	deps.jackettClient = jackett.New(deps.cfg.Jackett.URL, deps.cfg.Jackett.APIKey)
	deps.localBrowser = local.NewBrowser(deps.cfg.External.Mounts)
	deps.localStream = localstream.NewRegistry(deps.cfg.External.LocalReadaheadMB)
	deps.addCleanup(deps.localStream.Close)
	// Global move/copy progress tracker, shared by the post-download move (worker)
	// and the Local-tab/promote/AI moves (handlers) → the Transfers dock.
	deps.transferTracker = transfer.New(deps.cfg.Stream.MaxConcurrentTransfers)
	deps.uploadTracker = newUploadTracker()
	deps.eventHub = events.NewHub()
	deps.addCleanup(deps.eventHub.Close)
	deps.transferTracker.SetOnChange(func(userID int) {
		deps.eventHub.PublishUser(userID, "transfers", map[string]bool{"changed": true})
	})
	deps.webSearch = imagesearch.Default()
	deps.mlr = mailer.New(deps.cfg.SMTP)
	deps.restart = make(chan struct{}, 1)

	initDB(deps)
	initPrivateRoots(deps)
	initHistoryStore(deps)
	deps.streamCfg = prepareStreamConfig(deps.cfg, deps.restart)
	// Persist local-file thumbnails under stream DataDir so they survive restarts.
	lh.SetLocalThumbCacheDir(filepath.Join(deps.streamCfg.DataDir, ".thumbs", "local"))
	initLocalCache(deps)
	initStreamer(deps)
	initLibraryStore(deps)
	initAudioMetaStore(deps)
	deps.lyricsClient = lyrics.New()
	deps.musicTrending = musictrending.New()
	initPlaylistsStore(deps)
	initAuth(deps) // the queue must have its policy before the first tick
	initQueue(deps)
	initPushStore(deps)
	initWatchlistStore(deps)
	deps.subtitleClient = initSubtitles(deps.cfg)
	initSubtitlesAuto(deps)
	migrateUserSubpathMounts(deps)
	deps.promoteDests = buildPromoteDests(deps.cfg)
	deps.destinations = newDestinationService(deps)
	initEdgeLibraries(deps)
	initHLSManager(deps)
	initPublication(deps)
	initWatchFolder(deps)
	initCast(deps)
	if deps.cfg.IsEdge() {
		// The boot purge wipes EVERY user's incognito rows — on an edge that would
		// kill sessions live on the primary. Keep only the TTL loop for its own.
		handlers.StartIncognitoReaperLoop(deps.historyStore, deps.libraryStore)
	} else {
		handlers.StartIncognitoReaper(deps.historyStore, deps.libraryStore)
	}
	startStreamWorkers(deps)
	startTranscodeProbe()
	return deps
}

// initPrivateRoots learns which folders hold private Drive files before
// anything serves or moves a local file.
func initPrivateRoots(deps *appDeps) {
	if deps.db == nil {
		return
	}
	ctx, stop := context.WithCancel(context.Background())
	deps.addCleanup(stop)
	privateroots.Default.OnChange(deps.localBrowser.InvalidateAll)
	privateroots.Default.Start(ctx, deps.db)
}

func initLocalCache(deps *appDeps) {
	if deps.cfg.External.DisableLocalCache {
		log.Printf("Whole-file local prefetch cache: disabled by configuration")
		return
	}
	// Dedicated cache for pre-fetching whole files from slow mounts (rclone).
	cache, err := localcache.New(filepath.Join(deps.streamCfg.DataDir, "local-cache"), deps.cfg.External.LocalCacheGB)
	if err != nil {
		log.Printf("Warning: local cache init failed: %v — local caching disabled", err)
		return
	}
	deps.localCache = cache
	deps.addCleanup(cache.Close)
}

func newDestinationService(deps *appDeps) *handlers.DestinationService {
	ds := newDestinationList(deps)
	ds.DefaultDir = deps.cfg.Stream.DownloadDir
	if deps.localBrowser != nil {
		ds.LiveMounts = deps.localBrowser.Config
	}
	if deps.access != nil {
		ds.Allowed = func(userID int, base, subdir string) (bool, error) {
			ctx, cancel := context.WithTimeout(context.Background(), destinationCheckTimeout)
			defer cancel()
			return deps.access.DestinationAllowed(ctx, userID, base, subdir)
		}
	}
	return ds
}

// destinationCheckTimeout bounds one policy answer about a download destination.
const destinationCheckTimeout = 5 * time.Second

func newDestinationList(deps *appDeps) *handlers.DestinationService {
	return &handlers.DestinationService{
		Mounts:    deps.cfg.External.Mounts,
		Promote:   deps.promoteDests,
		SharedDir: deps.cfg.Stream.SharedDir,
		ResolveUser: func(userID int) string {
			if deps.authStore == nil {
				return ""
			}
			u, err := deps.authStore.GetUserByID(context.Background(), userID)
			if err != nil || u == nil {
				return ""
			}
			return u.Username
		},
	}
}

func startStreamWorkers(deps *appDeps) {
	if deps.streamSrv == nil {
		return
	}
	// Cancellable so graceful shutdown stops these loops before stores close.
	workerCtx, cancelWorkers := context.WithCancel(context.Background())
	deps.addCleanup(cancelWorkers)
	metrics.StartWorker(workerCtx, deps.streamSrv, deps.hlsMgr)
	streamer.StartBandwidthScheduler(workerCtx, deps.streamSrv, deps.cfg)
	startTorrentTotals(deps)
}

// serveUntilShutdown listens, waits for stop signal/restart, then drains transfers.
func serveUntilShutdown(deps *appDeps, srv *http.Server) {
	serverErr := make(chan error, 1)
	go func() {
		if err := srv.ListenAndServe(); err != nil && err != http.ErrServerClosed {
			serverErr <- err
		}
	}()

	quit := make(chan os.Signal, 1)
	signal.Notify(quit, syscall.SIGINT, syscall.SIGTERM)
	select {
	case err := <-serverErr:
		deps.runCleanup() // explicit before fatal (defer does not run on log.Fatalf)
		log.Fatalf("HTTP server failed: %v", err)
	case sig := <-quit:
		log.Printf("Signal %s received — graceful shutdown started...", sig)
	case <-deps.restart:
		log.Printf("VPN forwarded port changed — graceful shutdown for rebind (restart policy recreates the process)...")
	}

	log.Printf("graceful shutdown starting (budget %s: http drain %s + transfers %s + cleanup %s + margin %s)", shutdownBudget(), httpDrainTimeout, transferDrainTimeout, cleanupHardDeadline, shutdownMargin)
	shutdownCtx, cancel := context.WithTimeout(context.Background(), httpDrainTimeout)
	defer cancel()
	if err := shutdownHTTP(shutdownCtx, srv, deps.eventHub, deps.uploadTracker, uploadDrainTimeout); err != nil {
		log.Printf("HTTP shutdown error: %v", err)
	}
	waitInFlightTransfers(deps)
	log.Printf("HTTP server stopped — running cleanups (anacrolix, stores, worker)...")
}

// shutdownHTTP closes event streams before draining HTTP connections. When
// the short general drain expires with local uploads still in flight, they
// get their own bounded window (uploadDrain) before Close() cuts them: a
// long upload that started before the signal lands whole instead of leaving
// a partial file behind (its handler removes partials on error).
func shutdownHTTP(ctx context.Context, srv *http.Server, hub *events.Hub, uploads *uploadTracker, uploadDrain time.Duration) error {
	hub.Close()
	err := srv.Shutdown(ctx)
	if n := uploads.ActiveCount(); n > 0 {
		slog.Info("waiting for in-flight local uploads before closing connections", "uploads", n, "drain", uploadDrain)
		waitCtx, cancel := context.WithTimeout(context.Background(), uploadDrain)
		drained := uploads.WaitIdle(waitCtx)
		if drained {
			slog.Info("in-flight local uploads finished during shutdown")
			// Upload handlers decrement before net/http finishes flushing the
			// response buffer to the socket. Wait within the remaining upload
			// drain budget for connections to go idle so clients do not see EOF.
			_ = srv.Shutdown(waitCtx)
		} else {
			slog.Info("upload drain window elapsed; closing remaining connections", "uploads", uploads.ActiveCount())
		}
		cancel()
	}
	closeErr := srv.Close()
	if err != nil && !errors.Is(err, context.DeadlineExceeded) {
		if closeErr != nil {
			return errors.Join(err, closeErr)
		}
		return err
	}
	if err != nil {
		slog.Info("HTTP drain window elapsed; closed remaining connections", "drain", httpDrainTimeout)
	}
	return closeErr
}

// waitInFlightTransfers gives active moves a bounded drain window before stores close.
func waitInFlightTransfers(deps *appDeps) {
	n := deps.transferTracker.ActiveCount()
	if n == 0 {
		return
	}
	log.Printf("Waiting for %d in-flight transfer(s) (up to %s)...", n, transferDrainTimeout)
	waitCtx, waitCancel := context.WithTimeout(context.Background(), transferDrainTimeout)
	defer waitCancel()
	if deps.transferTracker.WaitIdle(waitCtx) {
		log.Printf("Transfers completed.")
		return
	}
	log.Printf("Timeout — %d transfer(s) still active; they will be resumed on the next boot.", deps.transferTracker.ActiveCount())
}
