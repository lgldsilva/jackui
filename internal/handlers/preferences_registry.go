package handlers

import (
	"math"
	"time"

	"github.com/lgldsilva/jackui/internal/config"
	"github.com/lgldsilva/jackui/internal/streamer"
)

// Preference groups, one per section of the preferences page.
const (
	prefGroupSpeed      = "speed"
	prefGroupConnection = "connection"
	prefGroupBitTorrent = "bittorrent"
	prefGroupDownloads  = "downloads"
	prefGroupAdvanced   = "advanced"
)

// maxPrefInt bounds integers without a tighter limit: every unit conversion the
// server does on them (MiB, GiB, minutes) still fits in an int64.
const maxPrefInt = math.MaxInt32

// preference declares one key of /api/preferences. The type comes from field and
// def, so adding a key is adding one entry to preferences. Everything listed is
// returned to the web: never add a secret (key, token, password or an URL that
// carries one).
type preference struct {
	key   string
	group string
	// field returns a pointer (*int, *int64, *bool, *string or *[]string) into c.
	field func(c *config.Config) any
	// def is the value in force when nothing is configured: int64, bool, string
	// or []string.
	def      any
	min, max int64    // integers only; max 0 = maxPrefInt
	options  []string // accepted strings
	// zeroIsDefault marks integers whose stored 0 means "use def".
	zeroIsDefault bool

	// restart marks settings read only at boot; the others need apply unless the
	// server reads them from the config on every use.
	restart bool
	apply   func(*config.Config, *streamer.Streamer)
	// effective overrides the value in force, when it is not the saved one.
	effective func(*config.StreamConfig) any

	env        string
	envManaged func(name string) bool
	// primaryOnly settings do nothing on an edge node.
	primaryOnly bool
}

func applyCacheTTL(cfg *config.Config, s *streamer.Streamer) {
	st := cfg.StreamSnapshot()
	s.SetCacheTTL(st.CacheTTLDays, st.CacheTTLFavorites)
}

func applyBandwidth(cfg *config.Config, s *streamer.Streamer) { s.ApplyBandwidth(cfg, time.Now()) }

// preferences lists the keys in the order they are validated. Names match the
// fields of /api/stream/settings and /api/downloads/settings.
var preferences = []preference{
	{key: "maxDownloadRate", group: prefGroupSpeed, def: int64(0), max: streamer.MaxRateLimit,
		field: func(c *config.Config) any { return &c.Stream.MaxDownloadRate }, apply: applyBandwidth,
		effective: func(st *config.StreamConfig) any { return streamer.ResolveBandwidth(*st, time.Now()).Down },
		env:       "JACKUI_STREAM_DOWN_MBPS", envManaged: config.EnvRateManaged},
	{key: "maxUploadRate", group: prefGroupSpeed, def: int64(0), max: streamer.MaxRateLimit,
		field: func(c *config.Config) any { return &c.Stream.MaxUploadRate }, apply: applyBandwidth,
		effective: func(st *config.StreamConfig) any { return streamer.ResolveBandwidth(*st, time.Now()).Up },
		env:       "JACKUI_STREAM_UP_MBPS", envManaged: config.EnvRateManaged},

	{key: "maxConnsPerTorrent", group: prefGroupConnection, def: int64(defMaxConnsPerTorrent), zeroIsDefault: true, restart: true,
		field: func(c *config.Config) any { return &c.Stream.MaxConnsPerTorrent },
		env:   "JACKUI_MAX_CONNS", envManaged: config.EnvIntManaged},
	{key: "halfOpenConns", group: prefGroupConnection, def: int64(defHalfOpenConns), zeroIsDefault: true, restart: true,
		field: func(c *config.Config) any { return &c.Stream.HalfOpenConns },
		env:   "JACKUI_HALF_OPEN", envManaged: config.EnvIntManaged},
	{key: "peersHighWater", group: prefGroupConnection, def: int64(defPeersHighWater), zeroIsDefault: true, restart: true,
		field: func(c *config.Config) any { return &c.Stream.PeersHighWater },
		env:   "JACKUI_PEERS_HIGH", envManaged: config.EnvIntManaged},

	{key: seedTrackersKey, group: prefGroupBitTorrent, def: []string{}, primaryOnly: true,
		field: func(c *config.Config) any { return &c.Stream.SeedTrackers },
		env:   "JACKUI_SEED_TRACKERS", envManaged: config.EnvTextManaged},

	{key: "maxActive", group: prefGroupDownloads, def: int64(3), min: 1, primaryOnly: true,
		field: func(c *config.Config) any { return &c.DownloadsQueue.MaxActive },
		env:   "JACKUI_DL_MAX_ACTIVE", envManaged: config.EnvIntManaged},
	{key: "perUserMaxActive", group: prefGroupDownloads, def: int64(0), primaryOnly: true,
		field: func(c *config.Config) any { return &c.DownloadsQueue.PerUserMaxActive },
		env:   "JACKUI_DL_PER_USER_MAX", envManaged: config.EnvIntManaged},
	{key: "maxConcurrentVerify", group: prefGroupDownloads, def: int64(1), min: 1, primaryOnly: true,
		field: func(c *config.Config) any { return &c.DownloadsQueue.MaxConcurrentVerify },
		apply: func(cfg *config.Config, s *streamer.Streamer) {
			s.SetVerifyConcurrency(cfg.DownloadsQueueSnapshot().MaxConcurrentVerify)
		},
		env: "JACKUI_DL_MAX_CONCURRENT_VERIFY", envManaged: config.EnvIntManaged},
	{key: "stallThresholdMin", group: prefGroupDownloads, def: int64(30), min: 1, primaryOnly: true,
		field: func(c *config.Config) any { return &c.DownloadsQueue.StallThresholdMin },
		env:   "JACKUI_DL_STALL_MIN", envManaged: config.EnvIntManaged},
	// min 1: only the environment can pin 0 (never pause), see config.applyDownloadsQueueEnv.
	{key: "maxStalls", group: prefGroupDownloads, def: int64(3), min: 1, primaryOnly: true,
		field: func(c *config.Config) any { return &c.DownloadsQueue.MaxStalls },
		env:   "JACKUI_DL_MAX_STALLS", envManaged: config.EnvIntManaged},
	// min 1, unlike the older PUT: a stored 0 reloads as the default.
	{key: "agingStepMin", group: prefGroupDownloads, def: int64(60), min: 1, primaryOnly: true,
		field: func(c *config.Config) any { return &c.DownloadsQueue.AgingStepMin },
		env:   "JACKUI_DL_AGING_STEP_MIN", envManaged: config.EnvIntManaged},
	{key: "agingCap", group: prefGroupDownloads, def: int64(150), min: 1, primaryOnly: true,
		field: func(c *config.Config) any { return &c.DownloadsQueue.AgingCap },
		env:   "JACKUI_DL_AGING_CAP", envManaged: config.EnvIntManaged},
	{key: "rotationEnabled", group: prefGroupDownloads, def: false, primaryOnly: true,
		field: func(c *config.Config) any { return &c.DownloadsQueue.RotationEnabled },
		env:   "JACKUI_DL_ROTATION", envManaged: config.EnvFlagManaged},
	{key: "autoPromoteArr", group: prefGroupDownloads, def: false, primaryOnly: true,
		field: func(c *config.Config) any { return &c.DownloadsQueue.AutoPromoteArr },
		env:   "JACKUI_DL_AUTO_PROMOTE_ARR", envManaged: config.EnvFlagManaged},
	{key: "transferConcurrencyMode", group: prefGroupDownloads, def: transferModeAuto, primaryOnly: true,
		options: []string{transferModeAuto, transferModeSerial, transferModeParallel},
		field:   func(c *config.Config) any { return &c.Stream.TransferConcurrencyMode }},

	{key: "readaheadMB", group: prefGroupAdvanced, def: int64(defReadaheadMB), zeroIsDefault: true,
		field: func(c *config.Config) any { return &c.Stream.ReadaheadMB },
		apply: func(cfg *config.Config, s *streamer.Streamer) {
			s.SetStreamReadahead(cfg.StreamSnapshot().ReadaheadMB)
		},
		env: "JACKUI_READAHEAD_MB", envManaged: config.EnvIntManaged},
	{key: "storageBackend", group: prefGroupAdvanced, def: config.StorageBackendFile, restart: true,
		options: []string{config.StorageBackendFile, config.StorageBackendMmap},
		field:   func(c *config.Config) any { return &c.Stream.StorageBackend },
		env:     "JACKUI_STORAGE_BACKEND", envManaged: config.EnvTextManaged},
	{key: "pieceHashers", group: prefGroupAdvanced, def: int64(defPieceHashers), zeroIsDefault: true, restart: true,
		field: func(c *config.Config) any { return &c.Stream.PieceHashers },
		env:   "JACKUI_PIECE_HASHERS", envManaged: config.EnvIntManaged},
	{key: "maxCacheGB", group: prefGroupAdvanced, def: int64(0), restart: true,
		field: func(c *config.Config) any { return &c.Stream.MaxCacheGB },
		env:   "JACKUI_STREAM_MAX_GB", envManaged: config.EnvIntManaged},
	{key: "cacheTTLDays", group: prefGroupAdvanced, def: int64(0), max: streamer.MaxCacheTTLDays,
		field: func(c *config.Config) any { return &c.Stream.CacheTTLDays }, apply: applyCacheTTL,
		env: "JACKUI_CACHE_TTL_DAYS", envManaged: config.EnvIntManaged},
	{key: "cacheTTLFavorites", group: prefGroupAdvanced, def: false,
		field: func(c *config.Config) any { return &c.Stream.CacheTTLFavorites }, apply: applyCacheTTL},
	{key: "hlsMediaRenditions", group: prefGroupAdvanced, def: false,
		field: func(c *config.Config) any { return &c.Stream.HLSMediaRenditions },
		env:   "JACKUI_HLS_MEDIA_RENDITIONS", envManaged: config.EnvHLSRenditionsManaged},
}
