package main

import (
	"context"
	"log"
	"time"

	"github.com/anacrolix/torrent/metainfo"
	"github.com/lgldsilva/jackui/internal/audiometa"
	"github.com/lgldsilva/jackui/internal/boundedfs"
	"github.com/lgldsilva/jackui/internal/downloads"
	"github.com/lgldsilva/jackui/internal/handlers"
	"github.com/lgldsilva/jackui/internal/history"
	"github.com/lgldsilva/jackui/internal/httpretry"
	"github.com/lgldsilva/jackui/internal/library"
	"github.com/lgldsilva/jackui/internal/local"
	"github.com/lgldsilva/jackui/internal/playlists"
	"github.com/lgldsilva/jackui/internal/privateroots"
	"github.com/lgldsilva/jackui/internal/push"
	"github.com/lgldsilva/jackui/internal/streamer"
	"github.com/lgldsilva/jackui/internal/transfer"
	"github.com/lgldsilva/jackui/internal/watchlist"
)

func initHistoryStore(deps *appDeps) {
	store, err := history.New(deps.db)
	if err != nil {
		log.Printf("Warning: failed to open history store: %v — history disabled", err)
		return
	}
	deps.historyStore = store
	log.Printf("History store: PostgreSQL")
	if deps.cfg.IsEdge() {
		return // retention is a singleton job: the primary owns it
	}
	go func() {
		// Prune shortly after boot, then daily. Sleeping a full day BEFORE the
		// first pass meant an instance redeployed more often than that never
		// pruned `results` at all.
		time.Sleep(historyCleanupDelay)
		for {
			_ = store.Cleanup(context.Background(), 90*24*time.Hour)
			time.Sleep(24 * time.Hour)
		}
	}()
}

// historyCleanupDelay keeps the first retention pass out of the boot burst
// (migrations, piece verify, seed resume).
const historyCleanupDelay = 5 * time.Minute

func initLibraryStore(deps *appDeps) {
	if deps.streamSrv == nil {
		return
	}
	l, err := library.New(deps.db)
	if err != nil {
		log.Printf("Warning: library store init failed: %v", err)
		return
	}
	deps.libraryStore = l
	log.Printf("Library: PostgreSQL")
	if mc := deps.streamSrv.MetadataCache(); mc != nil {
		n, mErr := l.RefreshStalePrimary(context.Background(), func(hash string) (int, bool) {
			meta := mc.Get(context.Background(), hash)
			if meta == nil {
				return 0, false
			}
			return meta.PrimaryFile, true
		})
		if mErr != nil {
			log.Printf("Library: stale primary refresh failed: %v", mErr)
		} else if n > 0 {
			log.Printf("Library: refreshed %d stale primary_file_index entries from metadata cache", n)
		}
	}
}

// initAudioMetaStore opens the DEDICATED .audio-metadata.db (kept off the
// library/history handles so a lazy tag read on a slow mount never serialises
// behind a Continue-Watching page load). Optional: a failure just disables the
// tag/cover cache (handlers fall back to live parsing), it never blocks boot.
func initAudioMetaStore(deps *appDeps) {
	am, err := audiometa.New(deps.db)
	if err != nil {
		log.Printf("Warning: audio metadata store init failed: %v", err)
		return
	}
	deps.audioMetaStore = am
	log.Printf("Audio metadata: PostgreSQL")
}

func initPlaylistsStore(deps *appDeps) {
	if deps.streamSrv == nil {
		return
	}
	p, err := playlists.New(deps.db)
	if err != nil {
		log.Printf("Warning: playlists store init failed: %v", err)
		return
	}
	deps.playlistsStore = p
	log.Printf("Playlists: PostgreSQL")
}

// initQueue starts the downloads queue after the clients its worker is built
// with: the worker keeps what it was given.
func initQueue(deps *appDeps) {
	initTMDBClient(deps)
	initAIClient(deps)
	initDownloadsStore(deps)
}

func initDownloadsStore(deps *appDeps) {
	if deps.streamSrv == nil {
		return
	}
	d, err := downloads.New(deps.db)
	if err != nil {
		log.Printf("Warning: downloads store init failed: %v", err)
		return
	}
	deps.downloadsStore = d
	log.Printf("Downloads: PostgreSQL")
	wireTorrentLimits(deps.streamSrv, d)
	if deps.cfg.IsEdge() {
		// The queue lives in the shared DB but only the primary runs the worker:
		// a second worker would leech every active row, steal in-flight moves at
		// boot and reconcile away the primary's pending transfers.
		log.Printf("Downloads worker: disabled on edge node (primary %s owns the queue)", httpretry.HostOnly(deps.cfg.Node.PrimaryURL))
		return
	}
	startDownloadsWorker(deps, d)
}

// wireTorrentLimits applies the per-torrent rate limits users asked for to every
// torrent this node runs, now and whenever one starts or its owners change.
func wireTorrentLimits(s *streamer.Streamer, d *downloads.Store) {
	s.SetTorrentLimits(d.EffectiveLimits)
	d.OnLimitsChange(func(infoHash string) {
		var h metainfo.Hash
		if h.FromHexString(infoHash) == nil {
			s.ApplyTorrentLimits(h)
		}
	})
}

// startDownloadsWorker wires the primary-only side of downloads: pending-transfer
// resume, the completed-file resolvers and the queue worker itself.
func startDownloadsWorker(deps *appDeps, d *downloads.Store) {
	resumePendingTransfers(deps, d)

	// Wired BEFORE the per-file resolver: boot-time seeding gates on
	// HasFilePathResolver, so the batch one must already be in place by then.
	deps.streamSrv.SetFileLayoutResolver(completedLayoutResolver(d))
	deps.streamSrv.SetSeedSelection(seededFiles(d))
	deps.streamSrv.SetFilePathResolver(completedFileResolver(deps, d))
	deps.streamSrv.SetSeedHasDownload(seedHasDownload(d))

	var check downloads.DestinationCheck
	if deps.access != nil {
		check = deps.access.DownloadAllowed
	}
	worker := downloads.NewWorker(downloads.WorkerConfig{
		DownloadAllowed: check,
		Store:           d,
		Streamer:        deps.streamSrv,
		DataDir:         deps.streamCfg.DataDir,
		DownloadDir:     deps.cfg.Stream.DownloadDir,
		SharedDir:       deps.cfg.Stream.SharedDir,
		Interval:        2 * time.Second,
		NtfyBaseURL:     deps.cfg.Notifications.NtfyBaseURL,
		NtfyTopic:       deps.cfg.Notifications.NtfyDefaultTopic,
		NtfyToken:       deps.cfg.Notifications.NtfyToken,
		ResolveUsername: usernameResolver(deps),
		FallbackUser:    deps.cfg.Auth.AdminUsername,
		Settings:        queueSettingsFunc(deps),
		Jackett:         deps.jackettClient,
		AIClient:        deps.aiClient,
		TMDBClient:      deps.tmdbClient,
		Tracker:         deps.transferTracker,
		StorageRoots:    downloadStorageRoots(deps),
	})
	deps.downloadsWkr = worker
	worker.Start()
	deps.addCleanup(worker.Stop)
	log.Printf("Downloads worker started (tick=2s, ntfy=%v)", deps.cfg.Notifications.NtfyDefaultTopic != "")
}

// resumePendingTransfers opens the pending-transfers store, which persists
// move/promote copy intents so a deploy or crash mid-copy resumes them on the
// next boot (resume-aware copy finishes only what's left), and resumes what it
// holds. Best-effort — a failure here just disables resume.
func resumePendingTransfers(deps *appDeps, d *downloads.Store) {
	ts, err := transfer.OpenStore(deps.db)
	if err != nil {
		log.Printf("Warning: pending-transfers store init failed (resume disabled): %v", err)
		return
	}
	deps.pendingTransfers = ts
	resume := handlers.TransferResume{Pending: ts, Tracker: deps.transferTracker, Downloads: d, Streamer: deps.streamSrv,
		HiddenNow: handlers.HiddenNow(deps.streamSrv, deps.localBrowser, deps.authStore),
		Bases:     handlers.BuildPromoteDests(deps.cfg.Stream.SharedDir, buildPromoteDests(deps.cfg))}
	if deps.access != nil {
		resume.Allowed = deps.access.TransferAllowed
	}
	handlers.ReconcilePendingTransfers(resume)
}

func completedLayoutResolver(d *downloads.Store) func(metainfo.Hash, []string) map[int]string {
	return func(h metainfo.Hash, relPaths []string) map[int]string {
		ctx, cancel := context.WithTimeout(context.Background(), resolverDBTimeout)
		defer cancel()
		paths, err := d.GetCompletedPathsRel(ctx, h.HexString(), relPaths, -1)
		if err != nil {
			return nil
		}
		return paths
	}
}

// seededFiles tells the streamer which finished files the users still seed.
func seededFiles(d *downloads.Store) streamer.SeedSelection {
	return func(h metainfo.Hash) (func(int) bool, error) {
		ctx, cancel := context.WithTimeout(context.Background(), resolverDBTimeout)
		defer cancel()
		return d.SeededFiles(ctx, h.HexString())
	}
}

// completedFileResolver maps (info_hash, file index) to a completed file on this
// node's disk so streaming serves it without touching the swarm.
func completedFileResolver(deps *appDeps, d *downloads.Store) func(metainfo.Hash, int) (string, bool) {
	return func(h metainfo.Hash, fileIdx int) (string, bool) {
		// FileRelPath lets the store resolve files inside whole-torrent rows
		// (file_path = destination DIRECTORY) without activating the torrent.
		relPath := deps.streamSrv.FileRelPath(h, fileIdx)
		ctx, cancel := context.WithTimeout(context.Background(), resolverDBTimeout)
		defer cancel()
		path, err := d.GetCompletedPathRel(ctx, h.HexString(), fileIdx, relPath, -1)
		if err != nil || path == "" {
			return "", false
		}
		// Bounded under the Drive seed roots (a kept seed on a FUSE mount
		// must not hang the stream); plain for local disks.
		if st, err := boundedfs.DriveMounts.Stat(path); err != nil || st.IsDir() {
			return "", false
		}
		return path, true
	}
}

func usernameResolver(deps *appDeps) func(int) string {
	return func(userID int) string {
		if deps.authStore == nil {
			return ""
		}
		u, err := deps.authStore.GetUserByID(context.Background(), userID)
		if err != nil || u == nil {
			return ""
		}
		return u.Username
	}
}

// queueSettingsFunc is read by the worker each tick, so PUT /downloads/settings
// (which mutates deps.cfg.DownloadsQueue) takes effect without a restart.
func queueSettingsFunc(deps *appDeps) func() downloads.QueueSettings {
	return func() downloads.QueueSettings {
		q := deps.cfg.DownloadsQueueSnapshot()
		return downloads.QueueSettings{
			MaxActive:         q.MaxActive,
			PerUserMaxActive:  q.PerUserMaxActive,
			StallThresholdMin: q.StallThresholdMin,
			MaxStalls:         q.MaxStalls,
			AgingStepMin:      q.AgingStepMin,
			AgingCap:          q.AgingCap,
			RotationEnabled:   q.RotationEnabled,
			AutoPromoteArr:    q.AutoPromoteArr,
		}
	}
}

// migrateUserSubpathMounts relocates loose files at the root of any per-user
// (UserSubpath) mount into the owner's subdir, so turning a previously-shared
// mount into per-user doesn't hide existing files. Ownership comes from the
// downloads store (file_path → user_id → username); files with no download
// record (manual uploads, external sources) fall back to the admin's subdir.
// Idempotent and logged — runs every boot, a no-op once everything is scoped.
func migrateUserSubpathMounts(deps *appDeps) {
	// Ownership comes from the shared downloads rows, whose paths are the
	// primary's: on an edge nothing would match and files would land under admin.
	if deps.cfg.IsEdge() || deps.localBrowser == nil || deps.downloadsStore == nil || deps.authStore == nil {
		return
	}
	users, err := deps.authStore.ListUsers(context.Background())
	if err != nil {
		log.Printf("Warning: usersubpath migration skipped (list users: %v)", err)
		return
	}
	known := make(map[string]bool, len(users))
	for _, u := range users {
		known[u.Username] = true
	}
	fallback := deps.cfg.Auth.AdminUsername
	attribute := buildOwnerAttributor(deps)

	for _, m := range deps.cfg.External.Mounts {
		if private, err := privateroots.Default.Reaches(m.Path); !m.UserSubpath || private || err != nil {
			continue // a private Drive folder has no loose files to adopt, and a deleted account's folder must stay put
		}
		res, err := deps.localBrowser.MigrateToUserSubpath(m.Name, known, fallback, attribute)
		if err != nil {
			log.Printf("Warning: usersubpath migration for %q failed: %v", m.Name, err)
			continue
		}
		logMigrationResult(m.Name, res)
	}
}

// buildOwnerAttributor returns an attribute func mapping an absolute path to
// its owner's username via the downloads store (file_path → user_id → username).
func buildOwnerAttributor(deps *appDeps) func(abs string) (string, bool) {
	return func(abs string) (string, bool) {
		ctx, cancel := context.WithTimeout(context.Background(), resolverDBTimeout)
		defer cancel()
		dls, err := deps.downloadsStore.FindByPathPrefix(ctx, abs)
		if err != nil || len(dls) == 0 {
			return "", false
		}
		u, err := deps.authStore.GetUserByID(context.Background(), dls[0].UserID)
		if err != nil || u == nil {
			return "", false
		}
		return u.Username, true
	}
}

// logMigrationResult logs a per-mount migration summary and each moved entry;
// a no-op when nothing was moved.
func logMigrationResult(mount string, res local.MigrationResult) {
	if res.Conflicts > 0 {
		// A loose root entry couldn't be scoped because <user>/<name> already exists.
		// We no longer mint "name (1)" dups, so this just means a manual merge is due.
		log.Printf("UserSubpath migration %q: %d entr(ies) left at root — per-user dest already exists (manual merge needed)", mount, res.Conflicts)
	}
	if len(res.Moved) == 0 {
		return
	}
	log.Printf("UserSubpath migration %q: moved %d entr(ies), %d already scoped, %d active (.part, left in place)", mount, len(res.Moved), res.Skipped, res.Active)
	for _, e := range res.Moved {
		suffix := ""
		if e.Fallback {
			suffix = " (no owner → admin)"
		}
		log.Printf("  • %s → %s/%s", e.Name, e.ToUser, e.Name+suffix)
	}
}

// initPushStore opens the Web Push / in-app feed store and prepares the sender
// (generating the VAPID pair on first boot). Best-effort: failure only logs —
// the app works without push.
func initPushStore(deps *appDeps) {
	if deps.streamSrv == nil {
		return
	}
	p, err := push.New(deps.db)
	if err != nil {
		log.Printf("Warning: push store init failed: %v", err)
		return
	}
	deps.pushStore = p
	sender, err := push.NewSender(p)
	if err != nil {
		log.Printf("Warning: push sender init failed: %v", err)
		return
	}
	deps.pushSender = sender
	log.Printf("Web Push: enabled (PostgreSQL)")
}

func initWatchlistStore(deps *appDeps) {
	if deps.streamSrv == nil {
		return
	}
	w, err := watchlist.New(deps.db)
	if err != nil {
		log.Printf("Warning: watchlist store init failed: %v", err)
		return
	}
	deps.watchlistStore = w
	log.Printf("Watchlist: PostgreSQL")
	if deps.cfg.IsEdge() {
		// CRUD stays local; the scheduled checks (Jackett search, notify,
		// auto-download) run once, on the primary.
		log.Printf("Watchlist worker: disabled on edge node")
		return
	}
	interval := time.Duration(deps.cfg.Notifications.WatchlistInterval) * time.Minute
	if interval <= 0 {
		interval = 15 * time.Minute
	}
	notifier := &watchlist.NtfyPoster{BaseURL: deps.cfg.Notifications.NtfyBaseURL, Token: deps.cfg.Notifications.NtfyToken}
	worker := watchlist.NewWorker(w, deps.jackettClient, notifier, deps.cfg.Notifications.NtfyDefaultTopic, interval)
	if q := watchlistEnqueuer(deps); q != nil {
		worker.SetEnqueuer(q)
	}
	if deps.pushSender != nil {
		worker.SetUserNotifier(deps.pushSender)
	}
	worker.Start()
	deps.watchlistWkr = worker
	deps.addCleanup(worker.Stop)
	log.Printf("Watchlist worker: per-item scheduling (default interval=%s) default_topic=%v", interval, deps.cfg.Notifications.NtfyDefaultTopic != "")
}

// resolverDBTimeout bounds the downloads lookups made by the streamer's
// file-path resolvers, which run inside playback/seeding paths with no request.
const resolverDBTimeout = 10 * time.Second

// seedHasDownload tells the streamer whether a download row exists for a hash,
// so a seed whose files are unreachable for now (bulk mount late at boot) is
// never taken for a ghost and forgotten. On a lookup error it answers true.
func seedHasDownload(d *downloads.Store) streamer.SeedHasDownload {
	return func(hash metainfo.Hash) bool {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		owners, err := d.HashOwnerIDs(ctx, hash.HexString())
		return err != nil || len(owners) > 0
	}
}
