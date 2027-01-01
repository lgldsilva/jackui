package downloads

import (
	"context"
	"log"
	"net/http"
	"slices"
	"sync"
	"time"

	"github.com/anacrolix/torrent"
	"github.com/anacrolix/torrent/metainfo"

	"github.com/lgldsilva/jackui/internal/ai"
	"github.com/lgldsilva/jackui/internal/jackett"
	"github.com/lgldsilva/jackui/internal/streamer"
	"github.com/lgldsilva/jackui/internal/tmdb"
	"github.com/lgldsilva/jackui/internal/transfer"
)

// sourceSearcher is the subset of the Jackett client the worker needs for source
// rotation (Phase 2). An interface keeps the worker testable without a live client.
type sourceSearcher interface {
	Collect(ctx context.Context, query, category string, indexers []string, limits jackett.Limits) ([]jackett.Result, error)
}

// logFmtSetFilePathFailed is the shared log format for a failed SetFilePath
// (used in the 3 completion-move paths), kept as a const to avoid duplication.
const logFmtSetFilePathFailed = "downloads: failed to set file path for download %d: %v"

// QueueSettings are the live scheduling knobs the worker reads each tick. A nil
// Settings getter (or zero values) falls back to DefaultQueueSettings.
type QueueSettings struct {
	MaxActive         int  // GLOBAL ceiling: concurrent downloads across all users (streaming excluded)
	PerUserMaxActive  int  // per-user concurrent cap; 0 = no per-user limit
	StallThresholdMin int  // minutes with no progress AND no seeders before a demote
	MaxStalls         int  // stalls before the download is paused (0 = never pause, cycle forever)
	AgingStepMin      int  // queue aging: minutes of waiting per +1 bonus (0 disables)
	AgingCap          int  // ceiling on the aging bonus
	RotationEnabled   bool // Phase 2: on a no-seed stall, try alternative sources before demoting
	AutoPromoteArr    bool // route completed *arr (RPC) downloads straight into SharedDir/<category>
}

// DefaultQueueSettings mirrors the config defaults; used when no getter is wired.
func DefaultQueueSettings() QueueSettings {
	return QueueSettings{MaxActive: 3, PerUserMaxActive: 0, StallThresholdMin: 30, MaxStalls: 3, AgingStepMin: 60, AgingCap: 150}
}

func (q QueueSettings) sched() SchedSettings {
	return SchedSettings{MaxActive: q.MaxActive, PerUserMax: q.PerUserMaxActive, AgingStepMin: q.AgingStepMin, AgingCap: q.AgingCap}
}

// WorkerConfig groups the dependencies and options for creating a Worker.
type WorkerConfig struct {
	DownloadAllowed DestinationCheck // live policy check, nil when authentication is disabled
	Store           *Store
	Streamer        *streamer.Streamer
	DataDir         string // streamer DataDir — where anacrolix stores pieces
	DownloadDir     string // destination for completed files (empty = keep in DataDir)
	SharedDir       string // shared "completed downloads" tree for *arr auto-promote (empty = disabled)
	Interval        time.Duration
	NtfyBaseURL     string               // default https://ntfy.sh
	NtfyTopic       string               // global default topic; per-user override via store
	NtfyToken       string               // optional access token for protected topics (Authorization: Bearer)
	ResolveUsername func(int) string     // optional username resolver for per-user subdir
	FallbackUser    string               // per-user subdir to use when ResolveUsername fails (so a download NEVER lands at the bare mount root, where the UserSubpath migration would relocate it and create dup folders)
	Settings        func() QueueSettings // live queue settings; nil → DefaultQueueSettings
	Jackett         sourceSearcher       // Phase 2 source rotation; nil disables Jackett re-search
	AIClient        *ai.Client           // nil → no AI auto-rename on completion
	TMDBClient      *tmdb.Client         // enriches the AI rename; may be nil
	Tracker         *transfer.Tracker    // global move/copy progress; nil disables progress reporting
	StorageRoots    func() []string      // extra roots completed files may live under (mounts, promote dirs), for the missing-files sweep
}

// Worker reconciles download rows in the store with the running anacrolix
// torrent client. It runs a single ticker; each tick it:
//
//  1. Loads every row in status='downloading'
//  2. Ensures the underlying torrent is loaded in the streamer
//  3. Marks the target file for full download (priority = Normal across all pieces)
//  4. Samples bytes_completed and persists progress
//  5. Flips to 'completed' once all bytes are on disk; moves file to downloadDir
//
// The worker is singleton — start it once at boot. It owns the per-download
// state in `tracked` so we can cancel readers and unregister streamer
// protection on user-initiated cancel.
type Worker struct {
	downloadAllowed DestinationCheck
	store           *Store
	streamer        *streamer.Streamer
	dataDir         string          // streamer DataDir — where anacrolix stores pieces
	downloadDir     string          // destination for completed files (empty = keep in DataDir)
	sharedDir       string          // shared "completed downloads" tree for *arr auto-promote (empty = disabled)
	extraRoots      func() []string // WorkerConfig.StorageRoots
	interval        time.Duration

	mu      sync.Mutex
	tracked map[int]*trackedDL         // fully initialized, being sampled — by download.ID
	pending map[int]context.CancelFunc // init goroutine in flight — cancel on removal/stop
	// pendingHash maps an in-flight init's download.ID → its torrent hash, so
	// Remove can tell whether a SIBLING file of the same torrent is still being
	// resolved (and must keep the shared torrent alive) even before any member is
	// tracked. Populated alongside `pending` once the hash is known; cleared with
	// it. A zero hash (pre-metadata single-file init) means "hash unknown yet".
	pendingHash map[int]metainfo.Hash
	// pendingGen stamps each in-flight init with a generation (see
	// init_gen.go): a cancelled init that exits AFTER a newer init registered
	// for the same id must not clear, promote over or retry-count the newer one.
	pendingGen map[int]uint64
	pendingSeq uint64
	// pendingWant is the file an in-flight init already marked wanted, by
	// download.ID. A present nil claims the whole torrent. Cleared with the pending entry.
	pendingWant map[int]*torrent.File
	// prioMu serializes file-priority changes derived from tracked/pendingWant.
	// Lock order: prioMu before mu; never take prioMu while holding mu.
	prioMu  sync.Mutex
	retries initRetries // failed inits, by download.ID (worker_retry.go)
	// removed is a tombstone set of download IDs deleted via Remove(). An init
	// goroutine that was already resolving metadata when the delete landed must
	// NOT promote the row back into `tracked` (or re-register streamer
	// protection) — it checks this set before promoting. Entries are cleared
	// when the goroutine that observed the tombstone exits, so an ID reused by a
	// later Create starts clean.
	removed map[int]struct{}

	// drop drops a torrent from anacrolix. A field (defaulting to
	// streamer.Drop) instead of a direct call so the cancel/remove teardown is
	// unit-testable without a live torrent client.
	drop func(metainfo.Hash)

	// dropSeed drops a torrent AND its persisted auto-seed (streamer.DropSeed).
	// Used ONLY by the explicit user-removal path (Remove): without it the seeds
	// row survives and resumeSeeding resurrects the torrent on the next boot as
	// a live "Seeding" card. Lifecycle drops (move/tick) keep the plain `drop`
	// seam above — those must preserve auto-seed. Returns a refusal error
	// (viewer lease / background download) which the removal path ignores — the
	// row is being deleted regardless; at worst the idle reaper reclaims it.
	dropSeed func(metainfo.Hash) error

	// verifyFile reconciles one file's on-disk pieces (streamer.VerifyFile). A
	// seam so the sibling-adoption path can be tested against a verify that
	// blocks, which a real client only does under a busy verify queue.
	verifyFile func(context.Context, metainfo.Hash, int) error

	// activateSeed re-adds a completed row's torrent to seed it in place
	// (streamer.EnsureActive). A seam so Unarchive is testable without a
	// live swarm.
	activateSeed func(ctx context.Context, magnet string) error
	matchesSeed  func(metainfo.Hash) bool

	// hashLoaded reports whether a torrent is loaded (streamer.IsActive).
	// A seam so the archive sweep is testable without a live client.
	hashLoaded func(metainfo.Hash) bool
	// liveRowCheck reports whether a row other than exceptID still needs a
	// torrent (Store.OtherLiveRow). A seam so the sweep's per-torrent cost is
	// countable in tests.
	liveRowCheck func(ctx context.Context, infoHash string, exceptID int) (bool, error)
	// archiveMu serializes Archive, Unarchive and the archive sweep (see
	// worker_archive.go). Lock order: archiveMu before prioMu and mu.
	archiveMu sync.Mutex
	// arch is the archive bookkeeping (worker_archive_sweep.go).
	arch archiveState

	stop   chan struct{}
	doneWG sync.WaitGroup
	// life is the worker's own context, cancelled only by Stop(). Reads use it
	// (a read cut short at shutdown just skips the pass); status WRITES use
	// writeCtx, which keeps the values but not the cancellation, so a transition
	// in flight when Stop() lands is never dropped or left half-applied.
	life       context.Context
	cancelLife context.CancelFunc

	// ntfy notification config
	ntfyBaseURL string // default https://ntfy.sh
	ntfyTopic   string // global default topic; per-user override via store
	ntfyToken   string // optional access token for protected topics (Authorization: Bearer)
	ntfyClient  *http.Client

	// resolveUsername returns the username for a given userID (for per-user subdir).
	// nil or returning "" disables per-user isolation (legacy flat dir).
	resolveUsername func(userID int) string

	// fallbackUser is the per-user subdir used when resolveUsername transiently
	// fails (e.g. auth DB busy at boot). Keeps a download out of the bare mount
	// root, where the UserSubpath migration would relocate it into <user>/ and,
	// colliding with the live download, spawn "name (1)", "name (2)" dup folders.
	fallbackUser string

	// settings returns the live queue settings (read each tick). nil → defaults.
	settings func() QueueSettings

	// jackett re-searches for alternative sources during rotation. nil disables it.
	jackett sourceSearcher

	// AI auto-rename on completion: when aiClient != nil, a completed download is
	// re-organized Plex-style (best-effort, async). tmdbClient enriches it.
	aiClient   *ai.Client
	tmdbClient *tmdb.Client

	// tracker records post-download move progress (X/Y files, bytes, rate, ETA)
	// for the global Transfers dock. nil → no reporting (Job methods are nil-safe).
	tracker *transfer.Tracker
	// moveBackoff is the base delay between post-download move retries. A field
	// (not a const) so tests can shrink it; defaults to 2s in NewWorker.
	moveBackoff time.Duration

	// In-flight completion-move bookkeeping for the stuck-moving sweep, both
	// guarded by mu. movingActive holds every row whose move goroutine (or its
	// queued transfer-pool job) is owned by THIS process — set by checkCompletion
	// before SubmitFor, cleared when runCompletionMove returns. movingSince is
	// the dispatch timestamp. A `moving` row with neither entry is wedged (the
	// dispatch never happened or was lost) — the periodic sweep re-dispatches it.
	movingActive map[int]struct{}
	movingSince  map[int]time.Time
	// moves links each live `moving` row to its dispatched move
	// (completion_move.go), so a delete can cancel it. Guarded by mu.
	moves map[int]*completionMove
	// ticks counts tick() invocations for the bounded stuck-moving sweep cadence.
	ticks int

	// space checks the destination's free space (diskspace.go).
	space spaceGuard
}

// wholeTarget is the slice of *torrent.Torrent the worker needs for
// whole-torrent rows: marking everything wanted (DownloadAll) and aggregate
// progress. An interface (instead of using td.torrent directly) so init,
// progress and completion can be unit-tested with a fake — a real
// *torrent.Torrent can't be constructed without a live client.
type wholeTarget interface {
	BytesCompleted() int64
	Length() int64
	Files() []*torrent.File
	DownloadAll()
}

type trackedDL struct {
	id       int
	userID   int
	infoHash string
	hash     metainfo.Hash
	torrent  *torrent.Torrent
	// Exactly one of file/whole is set: file for single-file rows, whole for
	// FileIndexWholeTorrent rows (aggregate progress over the entire torrent).
	file              *torrent.File
	whole             wholeTarget
	name              string
	startedAt         time.Time
	lastProgressBytes int64     // bytes at the last forward sample (stall detection)
	lastProgressAt    time.Time // when bytes last advanced
}

// progress returns the completed/total byte counts for the row's target
// (single file or whole torrent). ok=false when there's no target yet.
func (td *trackedDL) progress() (completed, total int64, ok bool) {
	if td.whole != nil {
		return td.whole.BytesCompleted(), td.whole.Length(), true
	}
	if td.file != nil {
		return td.file.BytesCompleted(), td.file.Length(), true
	}
	return 0, 0, false
}

// verified reports whether the client has checked every piece of the target
// against its hash. progress also counts bytes that only arrived: the last ones
// may still be on their way to the disk, or be refused by the check.
func (td *trackedDL) verified() bool {
	if td.file != nil {
		return !slices.ContainsFunc(td.file.State(), func(p torrent.FilePieceState) bool { return !p.Complete })
	}
	if t, ok := td.whole.(interface {
		PieceStateRuns() torrent.PieceStateRuns
	}); ok {
		return !slices.ContainsFunc(t.PieceStateRuns(), func(r torrent.PieceStateRun) bool { return !r.Complete })
	}
	return true
}

// NewWorker constructs a worker from a config struct. Interval defaults to 2
// seconds when zero or negative. NtfyBaseURL defaults to "https://ntfy.sh"
// when empty.
func NewWorker(cfg WorkerConfig) *Worker {
	if cfg.Interval <= 0 {
		cfg.Interval = 2 * time.Second
	}
	if cfg.NtfyBaseURL == "" {
		cfg.NtfyBaseURL = "https://ntfy.sh"
	}
	life, cancelLife := context.WithCancel(context.Background())
	w := &Worker{
		downloadAllowed: cfg.DownloadAllowed,
		life:            life,
		cancelLife:      cancelLife,
		store:           cfg.Store,
		streamer:        cfg.Streamer,
		dataDir:         cfg.DataDir,
		downloadDir:     cfg.DownloadDir,
		sharedDir:       cfg.SharedDir,
		extraRoots:      cfg.StorageRoots,
		interval:        cfg.Interval,
		tracked:         make(map[int]*trackedDL),
		pending:         make(map[int]context.CancelFunc),
		pendingHash:     make(map[int]metainfo.Hash),
		pendingGen:      make(map[int]uint64),
		pendingWant:     make(map[int]*torrent.File),
		removed:         make(map[int]struct{}),
		arch:            newArchiveState(),
		stop:            make(chan struct{}),
		ntfyBaseURL:     cfg.NtfyBaseURL,
		ntfyTopic:       cfg.NtfyTopic,
		ntfyToken:       cfg.NtfyToken,
		ntfyClient:      &http.Client{Timeout: 10 * time.Second},
		resolveUsername: cfg.ResolveUsername,
		fallbackUser:    cfg.FallbackUser,
		settings:        cfg.Settings,
		jackett:         cfg.Jackett,
		aiClient:        cfg.AIClient,
		tmdbClient:      cfg.TMDBClient,
		tracker:         cfg.Tracker,
		moveBackoff:     2 * time.Second,
		movingActive:    make(map[int]struct{}),
		movingSince:     make(map[int]time.Time),
	}
	if cfg.Store != nil {
		w.liveRowCheck = cfg.Store.OtherLiveRow
	}
	if cfg.Streamer != nil {
		w.drop = cfg.Streamer.Drop
		w.dropSeed = cfg.Streamer.DropSeed
		w.verifyFile = cfg.Streamer.VerifyFile
		w.hashLoaded = cfg.Streamer.IsActive
		w.matchesSeed = cfg.Streamer.MatchesSeedTrackerCached
		cfg.Streamer.SetWriteErrorHandler(w.onWriteFault)
		w.activateSeed = func(ctx context.Context, magnet string) error {
			_, err := cfg.Streamer.EnsureActive(ctx, magnet)
			return err
		}
	}
	// Pre-register eviction protection + self-heal completed orphans (extracted
	// to keep NewWorker's cognitive complexity low).
	registerExistingDownloads(cfg)
	return w
}

// registerExistingDownloads pre-registers eviction protection for existing
// downloads. Completed rows are protected only in legacy mode (no downloadDir),
// where the file stays in DataDir; with a downloadDir they were already moved,
// so DataDir pieces can be LRU-freed — except orphans whose move was interrupted
// (isOrphanedCompletion), which are re-queued so the worker re-moves them.
func registerExistingDownloads(cfg WorkerConfig) {
	all, err := cfg.Store.ListAll(context.Background())
	if err != nil {
		return
	}
	for _, d := range all {
		switch {
		case d.Status == StatusFailed || d.Name == "":
			continue
		case d.Archived():
			bootArchived(cfg, d)
		case d.Status == StatusMoving:
			rescueInterruptedMove(cfg, d)
		case d.Status == StatusCompleted && cfg.DownloadDir != "":
			rescueOrphanCompletion(cfg, d)
		default:
			cfg.Streamer.RegisterDownload(d.Name)
		}
	}
}

// rescueOrphanCompletion re-queues a completed download whose moved file went
// missing while its cache source survives (a move interrupted by a restart), so
// the worker re-moves it. A healthy completed row (file present, or no cache
// source) is left alone. Extracted to keep registerExistingDownloads flat.
func rescueOrphanCompletion(cfg WorkerConfig, d Download) {
	// A kept seed points at an external copy (e.g. a Drive mount that may not
	// be up yet): never re-download it into the cache.
	if d.KeepSeeding || !isOrphanedCompletion(d, cfg.DataDir) {
		return
	}
	if err := cfg.Store.SetStatus(context.Background(), d.UserID, d.ID, StatusQueued); err != nil {
		log.Printf("downloads: failed to set status queued for existing download %d: %v", d.ID, err)
	}
	cfg.Streamer.RegisterDownload(d.Name)
	log.Printf("downloads: re-queued orphan #%d %q (file_path missing, source still in cache)", d.ID, d.Name)
}

// rescueInterruptedMove resumes a post-download move left in `moving` by a
// restart: it re-registers eviction protection (so the cache source survives
// until the re-move finishes) and flips the row back to `downloading`, so the
// next tick re-runs checkCompletion → re-dispatches the move. The move helpers
// are idempotent (already-moved files are skipped), so a partial move re-runs
// safely without re-downloading. This is the "retoma no restart" guarantee.
func rescueInterruptedMove(cfg WorkerConfig, d Download) {
	protectForMove(cfg, d)
	if err := cfg.Store.SetStatus(context.Background(), d.UserID, d.ID, StatusDownloading); err != nil {
		log.Printf("downloads: failed to rescue interrupted move #%d: %v", d.ID, err)
		return
	}
	log.Printf("downloads: resuming interrupted move #%d %q (was 'moving' → re-dispatching)", d.ID, d.Name)
}

// Start launches the worker loop in a goroutine. Idempotent on the caller side
// — call once. Returns immediately.
func (w *Worker) Start() {
	w.doneWG.Add(1)
	go w.run()
	// Boot order: free non-seed completed handles first (RSS/mmap), then reseed
	// only seed-tracker completed rows.
	go w.reconcileCompletedSeeding()
	w.startMissingSweep()
}

// reconcileCompletedSeeding runs once at boot: drop completed public torrents that
// may still be open (mmap pin), then re-activate seed-tracker completed rows.
func (w *Worker) reconcileCompletedSeeding() {
	w.dropCompletedNonSeedHandles()
	w.autoSeedCompleted()
}

// dropCompletedNonSeedHandles drops any active client handle for a COMPLETED
// download that is NOT a configured seed-tracker. Survives upgrades where
// download-to-bulk left the torrent open (and UI polls kept lastAccess warm).
// A keep_seeding row is pinned in the streamer instead (keepSeedingHash).
func (w *Worker) dropCompletedNonSeedHandles() {
	all, err := w.store.ListAll(w.readCtx())
	if err != nil {
		return
	}
	// A pack has one row per file: judge and drop each torrent once.
	matches := oncePerHash(w.matchesSeed)
	seeds := func(h metainfo.Hash) bool { return matches != nil && matches(h) }
	// Pin every kept seed first: another user's plain row of the same
	// torrent, listed earlier, must not drop a handle a later row keeps.
	pinned := map[metainfo.Hash]bool{}
	for _, d := range all {
		if h, ok := completedHash(d); ok && !pinned[h] && seeds(h) {
			pinned[h] = w.pinKeptSeed(d, h)
		}
	}
	dropped := map[metainfo.Hash]bool{}
	for _, d := range all {
		h, ok := completedHash(d)
		if !ok || dropped[h] || seeds(h) {
			continue
		}
		w.dropTorrent(h)
		dropped[h] = true
	}
	if len(dropped) > 0 {
		log.Printf("downloads: dropped %d completed non-seed torrent handle(s) at boot", len(dropped))
	}
}

// completedHash is a completed row's infohash (ok=false otherwise).
func completedHash(d Download) (metainfo.Hash, bool) {
	var h metainfo.Hash
	if d.Status != StatusCompleted || d.InfoHash == "" || h.FromHexString(d.InfoHash) != nil {
		return h, false
	}
	return h, true
}

// autoSeedCompleted re-activates, on boot, every COMPLETED download whose tracker
// is configured for continuous seeding (e.g. amigos-share) and that the user has
// NOT explicitly stopped. EnsureActive picks up the relocated storage (the file
// lives in bulk, outside the cache), so anacrolix verifies it in place and SEEDS
// — no re-download. Only `completed` rows qualify: a paused/failed/removed row or
// a completed row marked seed_stopped was stopped by the user and is left alone.
// Bounded concurrency keeps the metadata/verify storm in check.
//
// A torrent is activated ONCE however many completed rows (files, users) it
// has: SeedSource names only the torrent, so one call per row repeated the same
// work thousands of times on a big pack. The file selection is not widened:
// the storage layout comes from the completed rows, and activating wants no file.
func (w *Worker) autoSeedCompleted() {
	w.autoSeedCompletedWithContext(context.Background())
}

func (w *Worker) autoSeedCompletedWithContext(ctx context.Context) {
	all, err := w.store.ListAll(w.readCtx())
	if err != nil {
		return
	}
	sem := make(chan struct{}, 3)
	var wg sync.WaitGroup
	started := 0
	matches := oncePerHash(w.matchesSeed)
	activated := map[metainfo.Hash]bool{}
	for _, d := range all {
		h := parseHash(d.InfoHash)
		if activated[h] || !shouldAutoSeed(d, matches) {
			continue
		}
		activated[h] = true
		started++
		wg.Add(1)
		sem <- struct{}{}
		go func(d Download) {
			defer wg.Done()
			defer func() { <-sem }()
			ctx, cancel := context.WithTimeout(ctx, 90*time.Second)
			defer cancel()
			if err := w.activateSeed(ctx, d.SeedSource()); err != nil {
				log.Printf("downloads: auto-seed #%d %q failed: %v", d.ID, d.Name, err)
			}
		}(d)
	}
	if started > 0 {
		log.Printf("downloads: auto-seeding %d completed torrent(s) for seed-trackers", started)
	}
	wg.Wait()
}

// oncePerHash remembers match's answers for one pass over the rows (match parses
// the cached .torrent). Not safe for concurrent use.
func oncePerHash(match func(metainfo.Hash) bool) func(metainfo.Hash) bool {
	if match == nil {
		return nil
	}
	known := map[metainfo.Hash]bool{}
	return func(h metainfo.Hash) bool {
		answer, ok := known[h]
		if !ok {
			answer = match(h)
			known[h] = answer
		}
		return answer
	}
}

// shouldAutoSeed reports whether a completed download row is a candidate for the
// boot-time auto-seed pass. It filters out rows without info_hash, rows the user
// explicitly stopped or archived, and rows that lack
// a configured seed-tracker.
func shouldAutoSeed(d Download, matches func(metainfo.Hash) bool) bool {
	if d.Status != StatusCompleted || d.InfoHash == "" || d.SeedStoppedAt != nil || d.Archived() {
		return false
	}
	var h metainfo.Hash
	if err := h.FromHexString(d.InfoHash); err != nil {
		return false
	}
	return matches != nil && matches(h)
}

// pinKeptSeed pins a keep_seeding or seed_after row's torrent (unless the
// user stopped or archived it) so the streamer keeps it like a seed-tracker
// torrent; reports whether it did.
func (w *Worker) pinKeptSeed(d Download, h metainfo.Hash) bool {
	if (!d.KeepSeeding && !d.SeedAfter) || d.SeedStoppedAt != nil || d.Archived() {
		return false
	}
	if w.matchesSeed == nil || !w.matchesSeed(h) {
		return false
	}
	w.streamer.PinSeed(h)
	return true
}

// Stop signals the worker to exit and blocks until the loop returns. Safe to
// call multiple times if you guard with a sync.Once at the call site —
// otherwise close-of-closed-channel will panic.
func (w *Worker) Stop() {
	close(w.stop)
	if w.cancelLife != nil {
		w.cancelLife()
	}
	// Cancel any in-flight init goroutines so Stop doesn't block up to 90s
	// waiting on a slow EnsureActive/GotInfo.
	w.mu.Lock()
	for _, cancel := range w.pending {
		cancel()
	}
	w.mu.Unlock()
	w.doneWG.Wait()
}

// reconcile brings the in-memory torrent state in line with one DB row. Always
// safe to call repeatedly — no-ops if nothing has changed since last tick.
//
// First-time setup (resolving the magnet + waiting on metadata) can block for
// up to 90s on a slow swarm, so it runs in a goroutine (tracked via `pending`)
// instead of blocking the tick loop — otherwise one dead magnet would freeze
// progress for every other active download.
func (w *Worker) reconcile(d Download) {
	w.mu.Lock()
	td, exists := w.tracked[d.ID]
	_, isPending := w.pending[d.ID]
	w.mu.Unlock()

	if exists && !w.torrentStillActive(td) {
		w.mu.Lock()
		delete(w.tracked, d.ID)
		w.mu.Unlock()
		exists = false
	}
	if !exists && isPending {
		return
	}
	if !exists {
		w.startInit(d)
		return
	}
	w.sampleProgress(d, td)
	w.checkCompletion(d, td)
}

func (w *Worker) torrentStillActive(td *trackedDL) bool {
	c := w.streamer.Client()
	if c == nil {
		return false
	}
	_, ok := c.Torrent(td.hash)
	return ok
}

// setPendingLocked records an in-flight init under id: its cancel func and the
// torrent hash (parsed from the row's infoHash; zero when unknown). Caller holds
// w.mu. Keeps `pending` and `pendingHash` in lockstep so Remove can find a
// sibling still in init.
func (w *Worker) setPendingLocked(id int, infoHash string, cancel context.CancelFunc) uint64 {
	w.pendingSeq++
	if w.pendingGen == nil {
		w.pendingGen = make(map[int]uint64)
	}
	w.pendingGen[id] = w.pendingSeq
	w.pending[id] = cancel
	var h metainfo.Hash
	if infoHash != "" {
		_ = h.FromHexString(infoHash)
	}
	w.pendingHash[id] = h
	return w.pendingSeq
}

// clearPendingLocked drops an id's in-flight init bookkeeping (cancel + hash).
// Caller holds w.mu.
func (w *Worker) clearPendingLocked(id int) {
	delete(w.pending, id)
	delete(w.pendingHash, id)
	delete(w.pendingGen, id)
	delete(w.pendingWant, id)
}

// pendingSiblingLocked reports whether ANY in-flight init (other than excludeID)
// is resolving the same non-zero torrent hash — a sibling file of the same
// torrent still being set up, which must keep the shared torrent alive. Caller
// holds w.mu.
func (w *Worker) pendingSiblingLocked(hash metainfo.Hash, excludeID int) bool {
	if hash == (metainfo.Hash{}) {
		return false
	}
	for id, h := range w.pendingHash {
		if id != excludeID && h == hash {
			return true
		}
	}
	return false
}

// readCtx is the ctx for the worker's store reads: cancelled by Stop() only.
// Nil-safe for Workers built without NewWorker (tests).
func (w *Worker) readCtx() context.Context {
	if w == nil || w.life == nil {
		return context.Background()
	}
	return w.life
}

// writeCtx is the ctx for the worker's store writes: it survives Stop(), so a
// status transition (completion, move, demote, error) is applied whole or not at
// all by the database, never dropped between two paired steps by a shutdown.
func (w *Worker) writeCtx() context.Context {
	return context.WithoutCancel(w.readCtx())
}

// tickCtx is the ctx for the per-tick scans (active/moving/schedulable). Stop()
// joins run() AFTER the tick in flight, and that tick must complete (untrack
// removed rows, finish a completion) rather than abort on its first read, so the
// scans survive Stop() like the writes do; the loop itself ends via w.stop.
func (w *Worker) tickCtx() context.Context { return w.writeCtx() }

// RenamesWithAI reports whether completed downloads are renamed by the AI chain.
func (w *Worker) RenamesWithAI() bool { return w.aiClient != nil }
