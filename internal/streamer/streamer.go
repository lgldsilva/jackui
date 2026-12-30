// Package streamer manages active torrents for HTTP streaming.
// Torrents stay loaded while clients are reading; idle ones are evicted.
package streamer

import (
	"context"
	"fmt"
	"log"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	alog "github.com/anacrolix/log"
	"github.com/anacrolix/torrent"
	"github.com/anacrolix/torrent/metainfo"
	"github.com/anacrolix/torrent/storage"
	"golang.org/x/time/rate"

	"github.com/lgldsilva/jackui/internal/netguard"
)

// engineMaxEstablishedConns is the anacrolix default an unset
// Config.MaxConnsPerTorrent leaves in place, read from the library so the two
// cannot drift.
var engineMaxEstablishedConns = torrent.NewDefaultClientConfig().EstablishedConnsPerTorrent

// publicTrackers supplements eligible public torrents after metadata arrives.
var publicTrackers = [][]string{
	{"udp://tracker.opentrackr.org:1337/announce"},
	{"udp://open.tracker.cl:1337/announce"},
	{"udp://tracker.openbittorrent.com:6969/announce"},
	{"udp://exodus.desync.com:6969/announce"},
	{"udp://open.demonii.com:1337/announce"},
	{"udp://tracker.torrent.eu.org:451/announce"},
	{"udp://open.stealth.si:80/announce"},
	{"udp://tracker.tiny-vps.com:6969/announce"},
	{"udp://tracker.dler.org:6969/announce"},
	{"udp://explodie.org:6969/announce"},
	{"udp://opentracker.i2p.rocks:6969/announce"},
	{"udp://tracker1.bt.moack.co.kr:80/announce"},
	{"udp://tracker.bittor.pw:1337/announce"},
	{"udp://tracker.dump.cl:6969/announce"},
	{"udp://wepzone.net:6969/announce"},
	{"udp://retracker01-msk-virt.corbina.net:80/announce"},
	{"https://tracker.tamersunion.org:443/announce"},
	{"https://tracker.gbitt.info:443/announce"},
	{"http://tracker.openbittorrent.com:80/announce"},
	{"udp://tracker.0x7c0.com:6969/announce"},
}

// videoExtensions are formats we expose as streamable via the player.
// Anything not in this list is still available for download but won't be auto-selected.
var videoExtensions = map[string]bool{
	".mp4": true, ".m4v": true, ".mkv": true, ".webm": true,
	".avi": true, ".mov": true, ".wmv": true, ".flv": true,
	".ts": true, ".m2ts": true, ".mts": true, ".mpeg": true, ".mpg": true, ".ogv": true,
	".vob": true, ".divx": true, ".3gp": true, ".rmvb": true, ".rm": true, ".asf": true, ".f4v": true,
}

type Config struct {
	DataDir      string        // where pieces are written; subdirs per torrent
	IdleTimeout  time.Duration // drop torrent after this much inactivity (files stay)
	MetadataWait time.Duration // how long to block waiting for .torrent metadata
	// ViewerLeaseTTL bounds how long a viewer lease is trusted after the last
	// AcquireViewer. 0 = default (2h). A lease older than this no longer stops
	// the idle reaper — a client that died without DELETE /viewer would
	// otherwise pin the torrent against every teardown path forever.
	ViewerLeaseTTL time.Duration
	// StopAfter is how long nothing may access a stream-only torrent after its
	// last viewer left before the grace timer drops it (stops its download and
	// upload). 0 = the read guard (60s). Values below activeReadGuard are
	// raised to it — the first grace fire always lands inside the read guard,
	// so a shorter window could never be observed. Read-only after New.
	StopAfter    time.Duration
	MaxCacheSize int64 // total cache cap in bytes; 0 = unlimited (no eviction)
	// MaxDownloadRate caps inbound peer bandwidth in bytes/sec; 0 = unlimited.
	// Wired into the anacrolix ClientConfig.DownloadRateLimiter. Can be updated
	// at runtime via Streamer.SetRateLimits.
	MaxDownloadRate int64
	// MaxUploadRate caps outbound peer bandwidth in bytes/sec; 0 = unlimited.
	MaxUploadRate int64
	// JackettAddr is the host:port of the configured Jackett instance (port
	// defaulted from the scheme — see JackettAddrFromURL). The SSRF guard trusts
	// exactly that address (Jackett lives on the private LAN, so its download
	// links are legitimately private addresses) and the apikey below is injected
	// server-side so it never has to travel through the browser. Matching the
	// port matters: trusting the bare host would open every other service on
	// the Jackett box to SSRF, with the apikey attached.
	JackettAddr   string
	JackettAPIKey string
	// TrustedFetchAddrs are extra internal host:port entries (operator knob
	// JACKUI_TRUSTED_FETCH_ADDRS) the SSRF guard lets through besides Jackett.
	TrustedFetchAddrs []string
	// ListenPort is the BitTorrent peer port for inbound connections. 0 → DefaultPeerPort.
	// Behind a VPN this should be the provider's forwarded port so peers can
	// reach us (seed + better leech). See resolvePeerPort in main.
	ListenPort int
	// ── Performance / hardware tuning (0/"" = library default) ──
	// Readahead is the read-ahead buffer per streaming session, in bytes.
	// 0 → 32 MiB. Applied per Reader; mutable live via SetStreamReadahead.
	Readahead int64
	// StorageBackend: "file" (default, direct writes) or "mmap" (page cache).
	// Read only at client construction (New) — changing it requires a process restart.
	StorageBackend string
	// Peer/CPU tuning — only applied in New (require a restart). 0 = anacrolix
	// default (conns=50, half-open=25, peersHighWater=500, pieceHashers=2).
	MaxConnsPerTorrent int
	HalfOpenConns      int
	PeersHighWater     int
	PieceHashers       int
	// SeedTrackers lists tracker names or domains whose torrents should keep
	// seeding after use (not dropped). See Streamer.seedTrackers.
	SeedTrackers []string
}

// establishedConns is the per-torrent connection limit the client gives a newly
// added torrent (see applyPeerTuning); Resume restores the same one.
func (c Config) establishedConns() int {
	if c.MaxConnsPerTorrent > 0 {
		return c.MaxConnsPerTorrent
	}
	return engineMaxEstablishedConns
}

// FilePathResolver resolves an info_hash and file index to a local physical file path.
// Returns the file path and true if the file is completed and exists on disk.
type FilePathResolver func(hash metainfo.Hash, fileIdx int) (string, bool)

type Streamer struct {
	cfg Config
	// addGate is held for reading while the client opens a torrent, and for
	// writing by HoldAdds or Add cleanup; taken before mu.
	addGate sync.RWMutex
	// loopback says what was served to this node's own loopback peer, guarded by
	// loopbackMu; taken after addGate and before mu.
	loopbackMu sync.Mutex
	loopback   map[metainfo.Hash]*loopbackServe
	// A removed protected tracker can still receive a delayed stopped
	// announce by hash. Keep the hash (never the URL) for this client's life.
	protectedHashes map[metainfo.Hash]bool
	trackerHistory  map[metainfo.Hash]trackerHistory
	links           linkMagnets
	// bandwidthMu orders ApplyBandwidth calls; taken before mu.
	bandwidthMu sync.Mutex
	// seedHasDownload tells tickSeeds a hash has a download row (nil: unknown).
	seedHasDownload SeedHasDownload
	// torrentLimits is where per-torrent limits are stored and limitsRead
	// numbers its reads (torrent_limits.go).
	torrentLimits TorrentLimits
	limitsRead    uint64
	// jackettMu guards cfg.JackettAddr/JackettAPIKey, which PUT /config rewrites
	// while Add requests read them.
	jackettMu sync.RWMutex
	client    *torrent.Client
	inbound   *inboundPeers // nil in tests built without New
	mu        sync.Mutex
	active    map[metainfo.Hash]*entry
	// prioMu serializes torrent-wide priority changes, which run outside mu.
	// Taken before mu.
	prioMu sync.Mutex
	// addWaiters counts Adds still waiting for metadata per hash (guarded by
	// mu): concurrent Adds of one magnet share a single anacrolix handle, so a
	// giving-up Add may only Drop it when nobody else is waiting on it.
	addWaiters map[metainfo.Hash]int
	// verifying is the torrents JackUI is hashing right now (own lock).
	verifying verifyingSet
	// pinnedSeeds are torrents kept seeding regardless of their trackers
	// (PinSeed); guarded by mu.
	pinnedSeeds map[metainfo.Hash]struct{}
	// relocatedTorrents is the handle each hash was last opened with on the
	// relocated seed storage (IsRelocated); guarded by mu.
	relocatedTorrents map[metainfo.Hash]*torrent.Torrent
	// sources records where each handle reads its files from (CompleteFile).
	sources handleSources
	// relocatedFiles is the set of real paths each of those handles reads.
	relocatedFiles map[metainfo.Hash]map[string]bool
	// seedGates hides the unselected files of each of those handles.
	seedGates map[metainfo.Hash]*seedGate
	// seedSelection tells which finished files to seed; set once at startup.
	seedSelection SeedSelection
	// peerSnapshotsOverride replaces the PeerSnapshots read when set (nil in
	// production). Test seam for packages that can't build live peer
	// connections; guarded by mu.
	peerSnapshotsOverride func(metainfo.Hash) ([]PeerSnapshot, error)
	// mountFS stats relocated files: bounded under the Drive seed roots,
	// plain elsewhere; nil = boundedfs.DriveMounts.
	mountFS interface {
		Stat(string) (os.FileInfo, error)
	}
	favs  *FavoritesStore // optional — nil disables favorites protection
	cache *MetadataCache  // optional — nil disables instant-open snapshots
	stop  chan struct{}
	// closeOnce makes Close() idempotent: manual shutdown and the GC loop's
	// teardown can both call it, and close(s.stop) panics on a second close.
	closeOnce sync.Once
	// closing flips true inside Close() under s.mu: past that point no grace
	// timer may be armed (a late ReleaseViewerFor from a handler goroutine
	// that outlived the drain) nor honor an old generation. Guarded by mu.
	closing          bool
	lifetimeCtx      context.Context
	lifetimeCancel   context.CancelFunc
	filePathResolver FilePathResolver
	// fileLayoutResolver resolves a whole torrent at once (see seedlayout.go).
	fileLayoutResolver FileLayoutResolver
	// refusals: the announces trackers turned down (tracker_status.go).
	refusals *trackerRefusals
	// dlPieceCompletion is a shared, persistent (Bolt) piece-completion DB used by
	// the download-to-bulk storage (downloadStorage). Persistent so a restart
	// doesn't re-hash huge files sitting on the slow bulk disk. Shared across all
	// download torrents (Bolt indexes by infohash internally). nil → NewFileOpts
	// falls back to its own default completion under each baseDir (still persists).
	dlPieceCompletion storage.PieceCompletion
	// downloads holds torrent names that are part of a background-download
	// queue. They must NOT be evicted by enforceCacheLimit even when idle —
	// the user is waiting for the file to finish. The downloads worker
	// (internal/downloads) maintains this set via RegisterDownload /
	// UnregisterDownload.
	downloads map[string]struct{}
	// retained holds names whose on-disk data must survive the cache GC but
	// whose torrent must NOT be kept alive (archived downloads; see
	// RetainFiles). Only eviction (protectedLocked) reads it.
	retained map[string]struct{}
	// orphanStrikes counts consecutive gc ticks with more torrent handles in
	// the anacrolix client than entries in active — the regression detector
	// for the orphan-torrent retention fix (streamer_add.go). Guarded by mu.
	orphanStrikes int
	// metainfoDir holds serialized .torrent files keyed by info_hash so that
	// re-opening a previously-seen magnet skips the DHT metadata round-trip.
	metainfoDir string
	// relocatedLayouts is where each file of a relocatedTorrents handle is.
	relocatedLayouts map[metainfo.Hash]map[int]string
	// restoreMu excludes explicit stops only during the drop/re-add of S.
	restoreMu sync.RWMutex
	// twins are the replacement torrents running next to the seed they stand
	// for, by its hash. Lock order: restoreMu or replaceMu, twinMu, then mu.
	twinMu     sync.Mutex
	twinJobs   map[metainfo.Hash]*twinJob
	twins      map[metainfo.Hash]*seedTwin
	twinStatus map[replacement]string // last reconciliation, scoped to the saved file
	// replaceMu serializes the writes of the saved replacements.
	replaceMu sync.Mutex
	// miNames memoizes name→infohash per .torrent in metainfoDir (see
	// metainfo_names.go) so Stats() does not re-parse every file per tick.
	miNames metainfoNameCache
	// authors holds the authorship of .torrents being added; factsMemo what
	// the cached ones say (see metainfo_facts.go).
	authors   sync.Map // *addingAuthor → nil
	factsMemo metainfoFactsMemo
	// verifiedFiles tracks "hash-fileIdx" keys we've already hash-checked
	// against the disk this process lifetime, so we reconcile the cache for a
	// given file exactly once (not on every FileReader call).
	verifiedMu    sync.RWMutex
	verifiedFiles map[string]bool
	// verifyLim caps concurrent piece-hash jobs (disk I/O), independent of the
	// download scheduler's max_active (peer I/O). Live-tunable via
	// SetVerifyConcurrency. nil = unlimited (tests only).
	verifyLim *verifyLimiter
	// Global bandwidth limiters wired into the anacrolix client config. Mutated
	// in place via SetLimit/SetBurst — anacrolix re-reads the limit on every
	// chunk read/write.
	dlLimiter *rate.Limiter
	upLimiter *rate.Limiter
	// storageImpl is the storage backend when explicitly chosen (mmap). nil when
	// we use anacrolix's default FileStorage (managed internally by the client).
	// Closed on Close() to release mappings/handles.
	storageImpl storage.ClientImplCloser
	// readahead is the read-ahead buffer per stream, in bytes. Read under mu;
	// mutable live via SetStreamReadahead. 0 → streamReadaheadDefault.
	readahead int64
	// Eviction observability: lifetime counters bumped by evictCandidates and
	// surfaced via Stats(), so the cache UI can show how much the LRU has been
	// reclaiming (and when it last fired). Guarded by their own mutex so the
	// eviction path doesn't contend on s.mu while deleting from disk.
	evictMu        sync.Mutex
	evictedCount   int64
	evictedBytes   int64
	lastEvictionAt time.Time
	// ttl is the cache expiry by last use (cache_ttl.go); guarded by mu.
	ttl cacheTTL
	// fileListBuilds counts full per-file snapshots (buildInfo with files), the
	// O(files) operation hot paths must stay away from; tests pin that.
	fileListBuilds atomic.Int64
	// sizes memoizes idle entries' disk usage between cache-limit passes.
	sizes entrySizeCache
	// Test seams for the cache snapshot; nil = dirSizeAndMTime / favs.Names.
	measureEntry  func(path string) (int64, time.Time, error)
	favoriteNames func() (map[string]bool, error)
	// seedTrackers holds lower-cased substrings matched against a torrent's
	// announce URLs. A torrent whose trackers match is kept alive (seeding)
	// instead of being dropped by the idle reaper or after the last viewer
	// leaves — so private-tracker content (e.g. amigos-share) keeps uploading
	// and the user's ratio survives. Guarded by s.mu; mutable live via
	// SetSeedTrackers. seeds (optional) persists these hashes so seeding
	// resumes across restarts.
	seedTrackers []string
	seeds        *SeedsStore
	// faults tracks the torrents stopped by a failed write (write_errors.go).
	faults writeFaults
}

// streamReadaheadDefault is the streaming readahead when not configured: 32
// MiB. Calibrated for the HLS transcode path — below that the anacrolix Reader
// blocks waiting for the next piece and ffmpeg starves.
const streamReadaheadDefault = 32 << 20

// DefaultPeerPort is the inbound BitTorrent peer port used when none is
// configured (no VPN forwarded port, no JACKUI_PEER_PORT). Exported so the
// boot wiring can treat "fell back to default" identically to the streamer.
const DefaultPeerPort = 51469

// SetFilePathResolver registers the custom file path resolver function (typically querying the downloads DB).
func (s *Streamer) SetFilePathResolver(r FilePathResolver) {
	s.filePathResolver = r
}

// HasFilePathResolver reports whether the file-path resolver has been wired yet.
// Boot-time seed resumption waits on this so relocatedStorage (which needs the
// resolver to locate moved files) doesn't lose a race against the resolver being
// set — otherwise a resumed seed would fall back to the empty cache storage and
// show 0%.
func (s *Streamer) HasFilePathResolver() bool { return s.filePathResolver != nil }

// SetFavorites attaches the favorites store. Must be called before any GC tick.
func (s *Streamer) SetFavorites(f *FavoritesStore) { s.favs = f }

// SetSeeds attaches the persistent seed store (info_hash → magnet) so torrents
// kept alive for seeding are re-added on boot. Optional — nil disables
// persistence (seeding still works in-memory until the process exits).
func (s *Streamer) SetSeeds(st *SeedsStore) { s.seeds = st }

// SetSeedTrackers configures seed trackers during setup. Runtime callers
// use SaveSeedTrackers so a refused update is never persisted.
func (s *Streamer) SetSeedTrackers(trackers []string) {
	_ = s.SaveSeedTrackers(trackers, nil)
}

func (s *Streamer) installSeedTrackers(norm []string) []metainfo.Hash {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.seedTrackers = norm
	var old []metainfo.Hash
	for hash, e := range s.active {
		if e.t != nil && !s.matchesSeedTrackerLocked(e.t) && (e.seedPersisted || s.relocatedTorrents[hash] == e.t) {
			delete(s.pinnedSeeds, hash)
			old = append(old, hash)
		}
	}
	return old
}

// normalizeSeedTrackers lower-cases and trims entries, dropping empties.
func normalizeSeedTrackers(in []string) []string {
	var out []string
	for _, t := range in {
		if s := strings.ToLower(strings.TrimSpace(t)); s != "" {
			out = append(out, s)
		}
	}
	return out
}

// shouldKeepSeeding reports whether the torrent is pinned (PinSeed), or
// belongs to a configured seed-tracker and is not a ghost, and must therefore
// be kept alive instead of dropped. A ghost (tickSeeds: no data here for
// several ticks, no download row, opened only to list its files) is NOT kept:
// it would linger as an "active" torrent and announce with no data. Caller
// must hold s.mu (reads s.pinnedSeeds, s.seedTrackers and the entry).
func (s *Streamer) shouldKeepSeeding(t *torrent.Torrent) bool {
	if t == nil {
		return false
	}
	if _, pinned := s.pinnedSeeds[t.InfoHash()]; pinned {
		return true
	}
	if e, ok := s.active[t.InfoHash()]; ok && e.ghost {
		return false
	}
	return s.matchesSeedTrackerLocked(t)
}

// matchesSeedTrackerLocked reports whether t announces to a configured
// seed-tracker. Matching uses the announce host only —
// the same announce source buildInfo surfaces to the UI. Caller holds s.mu.
func (s *Streamer) matchesSeedTrackerLocked(t *torrent.Torrent) bool {
	if t == nil || len(s.seedTrackers) == 0 {
		return false
	}
	return matchesSeedTracker(announcesOf(t), s.seedTrackers)
}

// RegisterDownload marks a torrent (by directory name == torrent.Name()) as
// part of an in-progress background download. While registered, its on-disk
// pieces are protected from enforceCacheLimit eviction even if no one is
// streaming. Idempotent.

// Client exposes the underlying anacrolix torrent client so external packages
// (the downloads worker, primarily) can resolve a hash → *torrent.Torrent and
// inspect file progress without going through the streaming-oriented helpers.
func (s *Streamer) Client() *torrent.Client { return s.client }

// EnsureActive guarantees the streamer has a torrent loaded for the given
// magnet. Wraps the regular Add() pipeline so metadata cache + favorites
// stay consistent. Returns the InfoHash for callers that need to address
// the torrent directly.
func (s *Streamer) EnsureActive(ctx context.Context, magnet string) (metainfo.Hash, error) {
	info, err := s.Add(ctx, magnet)
	if err != nil {
		return metainfo.Hash{}, err
	}
	var h metainfo.Hash
	if err := h.FromHexString(info.InfoHash); err != nil {
		return metainfo.Hash{}, fmt.Errorf("invalid hash from streamer.Add: %w", err)
	}
	return h, nil
}

// Favorites returns the attached store (may be nil). Nil-safe receiver — when
// the streamer itself failed to init (some tests / degraded boots), handlers
// can still call s.Favorites() without panicking.
func (s *Streamer) Favorites() *FavoritesStore {
	if s == nil {
		return nil
	}
	return s.favs
}

// SetMetadataCache attaches the metadata snapshot cache. Optional — when set,
// every successful Add() persists the file list so the UI can render it
// instantly next time the same info_hash is opened.
func (s *Streamer) SetMetadataCache(c *MetadataCache) { s.cache = c }

// MetadataCache returns the attached cache (may be nil).
func (s *Streamer) MetadataCache() *MetadataCache { return s.cache }

// UpdateJackett refreshes the trusted Jackett address used by the SSRF guard
// and the apikey injected into its download links. Called after the user
// changes the Jackett config via the API. An unparseable URL clears the
// address (nothing Jackett-specific is trusted); the key is always replaced.
func (s *Streamer) UpdateJackett(rawURL, apiKey string) {
	s.jackettMu.Lock()
	defer s.jackettMu.Unlock()
	// Fail closed: an unusable URL clears the address instead of leaving the
	// previous host trusted (and receiving the new apikey).
	addr, ok := JackettAddrFromURL(rawURL)
	if !ok && rawURL != "" {
		log.Printf("[WARN] streamer: Jackett URL has no usable host:port; no Jackett address is trusted until it is fixed")
	}
	s.cfg.JackettAddr = addr
	s.cfg.JackettAPIKey = apiKey
}

// TrustedFetchAddrs returns every host:port the SSRF guard trusts for
// server-side .torrent fetches: the current Jackett address plus the
// operator's extra list. Safe for concurrent use; the slice is a copy.
func (s *Streamer) TrustedFetchAddrs() []string {
	s.jackettMu.RLock()
	defer s.jackettMu.RUnlock()
	out := make([]string, 0, 1+len(s.cfg.TrustedFetchAddrs))
	if s.cfg.JackettAddr != "" {
		out = append(out, s.cfg.JackettAddr)
	}
	return append(out, s.cfg.TrustedFetchAddrs...)
}

func (s *Streamer) jackett() (addr, apiKey string) {
	s.jackettMu.RLock()
	defer s.jackettMu.RUnlock()
	return s.cfg.JackettAddr, s.cfg.JackettAPIKey
}

func New(cfg Config) (*Streamer, error) {
	if cfg.DataDir == "" {
		cfg.DataDir = "./streams"
	}
	if cfg.IdleTimeout == 0 {
		cfg.IdleTimeout = 30 * time.Minute
	}
	if cfg.MetadataWait == 0 {
		cfg.MetadataWait = 60 * time.Second
	}
	if cfg.ListenPort == 0 {
		cfg.ListenPort = DefaultPeerPort
	}

	tcfg := torrent.NewDefaultClientConfig()
	tcfg.DataDir = cfg.DataDir
	// Tracker announces are dialed through the netguard SSRF guard (#350):
	// magnet/metainfo tracker hosts are re-resolved at dial time, so a host
	// that was public when admitted cannot be rebound to a private address.
	// A LAN tracker needs its exact host:port in JACKUI_TRUSTED_FETCH_ADDRS.
	tcfg.TrackerDialContext = netguard.TrackerDialContext(cfg.TrustedFetchAddrs)
	tcfg.TrackerListenPacket = netguard.TrackerListenPacket(cfg.TrustedFetchAddrs)
	tcfg.Seed = true
	tcfg.NoUpload = false
	tcfg.ListenPort = cfg.ListenPort
	inbound := &inboundPeers{}
	tcfg.Callbacks.CompletedHandshake = inbound.note
	// Reduce log noise
	tcfg.Logger = tcfg.Logger.WithFilterLevel(alog.Critical)
	refusals := &trackerRefusals{}
	tcfg.Slogger = slog.New(announceHandler{refusals: refusals})

	// Peer/CPU tuning: only overrides when configured (>0), otherwise keeps the
	// library's sensible default. Read only here — changing it requires a process restart.
	applyPeerTuning(tcfg, cfg)

	// Storage backend: mmap maps files into memory (page cache) for faster seeks;
	// file (default) writes directly. We keep the closer to release on Close().
	var storageImpl storage.ClientImplCloser
	if cfg.StorageBackend == "mmap" {
		storageImpl = storage.NewMMap(cfg.DataDir)
		tcfg.DefaultStorage = storageImpl
	}

	dlLimiter, upLimiter := newRateLimiters(tcfg, cfg.MaxDownloadRate, cfg.MaxUploadRate)

	s := new(Streamer)
	tcfg.MetainfoSourcesMerger = s.mergeSourceMetainfo
	client, err := torrent.NewClient(tcfg)
	if err != nil {
		return nil, fmt.Errorf("torrent client: %w", err)
	}

	// Per-torrent metainfo cache lives next to the pieces. Storing the parsed
	// .torrent file lets a future Add() skip the DHT round-trip entirely —
	// anacrolix can start downloading the moment the client knows the piece
	// hashes. Without this, even a magnet we've seen 10 times waits ~3-10s for
	// peers + DHT to deliver the metadata anew every cold-start.
	metainfoDir := filepath.Join(cfg.DataDir, ".metainfo")
	// #nosec G301 -- media/cache dir; 0755 intentional so the media server can read it
	_ = os.MkdirAll(metainfoDir, 0o755)

	// Shared persistent piece-completion DB for download-to-bulk storage. Lives in
	// the cache dir (it's only piece metadata — KB/MB), at a path DISTINCT from the
	// client's own completion DB so the two Bolt files never lock each other.
	dlCompletionDir := filepath.Join(cfg.DataDir, ".piece-completion-dl")
	// #nosec G301 -- media/cache dir; 0755 intentional so the media server can read it
	_ = os.MkdirAll(dlCompletionDir, 0o755)
	dlPieceCompletion, err := storage.NewBoltPieceCompletion(dlCompletionDir)
	if err != nil {
		log.Printf("streamer: download piece-completion DB unavailable (%v) — falling back to per-baseDir completion", err)
		dlPieceCompletion = nil
	}

	lifetimeCtx, lifetimeCancel := context.WithCancel(context.Background())
	*s = Streamer{
		cfg:               cfg,
		client:            client,
		inbound:           inbound,
		active:            make(map[metainfo.Hash]*entry),
		stop:              make(chan struct{}),
		lifetimeCtx:       lifetimeCtx,
		lifetimeCancel:    lifetimeCancel,
		downloads:         make(map[string]struct{}),
		metainfoDir:       metainfoDir,
		verifiedFiles:     make(map[string]bool),
		verifyLim:         newVerifyLimiter(1),
		dlLimiter:         dlLimiter,
		upLimiter:         upLimiter,
		storageImpl:       storageImpl,
		readahead:         cfg.Readahead,
		seedTrackers:      normalizeSeedTrackers(cfg.SeedTrackers),
		dlPieceCompletion: dlPieceCompletion,
		refusals:          refusals,
	}

	go s.gcLoop()
	return s, nil
}

// applyPeerTuning overrides the ClientConfig connection/peer/hasher limits when
// configured (>0). A value of 0 preserves the anacrolix library default.
func applyPeerTuning(tcfg *torrent.ClientConfig, cfg Config) {
	tcfg.EstablishedConnsPerTorrent = cfg.establishedConns()
	if cfg.HalfOpenConns > 0 {
		tcfg.HalfOpenConnsPerTorrent = cfg.HalfOpenConns
	}
	if cfg.PeersHighWater > 0 {
		tcfg.TorrentPeersHighWater = cfg.PeersHighWater
	}
	if cfg.PieceHashers > 0 {
		tcfg.PieceHashersPerTorrent = cfg.PieceHashers
	}
}

// streamReadahead returns the streaming readahead in bytes (configured or default).
func (s *Streamer) streamReadahead() int64 {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.readahead > 0 {
		return s.readahead
	}
	return streamReadaheadDefault
}

// SetStreamReadahead live-updates the streaming readahead (in MB). Takes effect
// from the next opened Reader. mb<=0 reverts to the default. No restart needed.
func (s *Streamer) SetStreamReadahead(mb int) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if mb <= 0 {
		s.readahead = 0
		return
	}
	s.readahead = int64(mb) << 20
}

// StreamReadaheadForTesting exposes the effective readahead (in bytes) so tests
// in other packages can check that a setter was applied.
func (s *Streamer) StreamReadaheadForTesting() int64 { return s.streamReadahead() }
