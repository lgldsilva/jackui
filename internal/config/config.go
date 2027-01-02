package config

import (
	"fmt"
	"os"
	"strings"

	"gopkg.in/yaml.v3"
)

type Config struct {
	Jackett struct {
		URL    string `yaml:"url"`
		APIKey string `yaml:"api_key"`
	} `yaml:"jackett"`
	DownloadClients []DownloadClient `yaml:"download_clients"`
	Port            int              `yaml:"port"`
	// DatabaseURL is the PostgreSQL DSN for the unified data store (the single
	// source of truth for all state). Env: JACKUI_DATABASE_URL (preferred) or
	// DATABASE_URL.
	DatabaseURL    string               `yaml:"database_url"`
	Stream         StreamConfig         `yaml:"stream"`
	Subtitles      SubtitlesConfig      `yaml:"subtitles"`
	Auth           AuthConfig           `yaml:"auth"`
	Notifications  NotificationsConfig  `yaml:"notifications"`
	TMDB           TMDBConfig           `yaml:"tmdb"`
	External       ExternalConfig       `yaml:"external"`
	AI             AIConfig             `yaml:"ai"`
	SMTP           SMTPConfig           `yaml:"smtp"`
	DownloadsQueue DownloadsQueueConfig `yaml:"downloads_queue"`
	// BaseURL is the public URL of the app (e.g. https://jackui.example.com),
	// used to build links in emails (reset/verify/invite). Falls back to the
	// request's Origin when empty.
	BaseURL string `yaml:"base_url"`
	// TrustedProxies lists the reverse proxies (IPs or CIDRs) whose
	// X-Forwarded-For / X-Real-IP headers are honoured when resolving the
	// client IP. Empty (default) trusts none: the client IP is the socket peer.
	// Env: JACKUI_TRUSTED_PROXIES (comma-separated).
	TrustedProxies []string `yaml:"trusted_proxies,omitempty"`

	// Node selects primary (default) vs edge in a multi-node deployment. Env-only
	// (never persisted): a role written into config.yaml by a Settings save would
	// keep a node on edge after the operator drops JACKUI_NODE_ROLE.
	Node NodeConfig `yaml:"-"`

	// Web tunes the browser-facing protections. Env-only (see WebConfig).
	Web WebConfig `yaml:"-"`

	// Publication is the experimental Drive publication pipeline. Env-only and
	// off by default.
	Publication PublicationConfig `yaml:"-"`

	// Watch is the watch folder (auto-add dropped .torrent/.magnet files).
	// Env-only and off by default.
	Watch WatchConfig `yaml:"-"`

	// Cast plays on DLNA TVs of the local network. Env-only and off by default.
	Cast CastConfig `yaml:"-"`

	// ChatEnabled turns on POST /api/chat/interpret (still requires auth and a
	// Free AI slot or ChatAI). Env-only and off by default.
	ChatEnabled bool         `yaml:"-"`
	ChatAI      ChatAIConfig `yaml:"-"`
	// ChatAITitles has ChatAI clean titles too, before the title chain. Env-only
	// and off by default: release names then go to that provider.
	ChatAITitles bool `yaml:"-"`

	// persist separates what config.yaml holds from the env-merged values in
	// this struct; nil for a Config that did not come from Load.
	persist *persistState
	// envWarnings holds the env overrides Load ignored as invalid.
	envWarnings []Warning
	// fileWarnings holds config.yaml values that were invalid before Load's
	// defaults replaced them (e.g. downloads_queue.max_active: -4 → 3).
	fileWarnings []Warning
}

// SMTPConfig configures outbound email (password reset, email verification,
// invites). Empty Host disables email — the relevant flows then expose a
// copyable link to the admin instead of sending mail.
type SMTPConfig struct {
	Host     string `yaml:"host"`
	Port     int    `yaml:"port"`
	Username string `yaml:"username"`
	Password string `yaml:"password"`
	From     string `yaml:"from"` // From: address; defaults to Username when empty
}

// AIConfig declares an OpenAI-compatible LLM fallback chain used to turn a messy
// torrent name into a clean title before the TMDB lookup. Entirely optional:
// with no providers/chain (or enabled:false) the resolver falls back to TMDB's
// own regex title cleaning. Providers are keyed by name; the chain references
// them by `provider` and is walked in order until one returns a usable title.
type AIConfig struct {
	Enabled   bool                  `yaml:"enabled"`
	Providers map[string]AIProvider `yaml:"providers"`
	Chain     []AIChainSlot         `yaml:"chain"`
	// MaxCostPer1M caps which models the benchmark will TEST (and thus pay for),
	// in USD per 1M tokens (blended prompt+completion). 0 (default) = free models
	// only — paid models are never called, so the benchmark spends nothing. Raise
	// it to also test paid models up to that price; the composite score then ranks
	// by cost too (cheaper wins), so it's value-based, not a binary free/paid flag.
	MaxCostPer1M float64 `yaml:"max_cost_per_1m"`
	// ElectricityPricePerKWh and LocalPowerWatts price the ENERGY of LOCAL models —
	// they aren't truly free (the GPU draws power). When the price is > 0 the
	// benchmark estimates a local model's $/1M from its measured latency × tokens ×
	// power × tariff, so a slow/power-hungry local model ranks below a fast
	// cloud-free one. Price 0 (default) keeps local at cost 0. Watts defaults to 250.
	ElectricityPricePerKWh float64 `yaml:"electricity_price_per_kwh"`
	LocalPowerWatts        float64 `yaml:"local_power_watts"`
}

type AIProvider struct {
	BaseURL string `yaml:"base_url"` // OpenAI-compatible base, e.g. https://api.groq.com/openai/v1
	APIKey  string `yaml:"api_key"`  // bearer token; empty for keyless backends (ollama)
	// PreferredModels overrides the built-in pick order for this provider's default chain
	// slot (empty → the defaultProviderModels fallback). It only biases WHICH model this
	// provider offers pre-benchmark; the chain ORDER is always the benchmark's job.
	PreferredModels []string `yaml:"preferred_models,omitempty"`
	// FreeModels overrides the pinned free-tier id list for providers whose free tier
	// can't be discovered (Google — its /models has no pricing). Empty → the default.
	// Update this instead of the code when a provider ships/reprices a free model.
	FreeModels []string `yaml:"free_models,omitempty"`
	// RPM caps requests-per-minute to this provider so a burst benchmark doesn't trip a
	// free-tier rate limit and leave models "incomplete". 0 → the built-in default (see
	// defaultProviderModels; Google's free tier is ~30/min). Set high to disable throttling.
	RPM int `yaml:"rpm,omitempty"`
}

type AIChainSlot struct {
	ID       string `yaml:"id"`       // unique label (used by the benchmark + logs)
	Provider string `yaml:"provider"` // key into Providers
	Model    string `yaml:"model"`    // model id sent to /chat/completions
	// Disabled lets the benchmark (Phase 3) park a model without deleting it.
	Disabled bool `yaml:"disabled"`
}

// DownloadsQueueConfig tunes the background-download scheduler: how many run at
// once, when a no-seed download is bumped to the back of the queue, and the
// queue's anti-starvation aging. RotationEnabled gates the Phase-2 automatic
// source rotation (re-search Jackett when a source dries up).
type DownloadsQueueConfig struct {
	MaxActive        int `yaml:"max_active"`          // GLOBAL ceiling: concurrent downloads across all users (streaming excluded); default 3
	PerUserMaxActive int `yaml:"per_user_max_active"` // per-user concurrent cap; 0 = no per-user limit (only the global ceiling applies); default 0
	// MaxConcurrentVerify caps disk-bound piece rechecks (VerifyFile) running at
	// once. Independent of MaxActive: you can download 5 torrents while only 1
	// multi-GB rehash runs on the bulk HDD. Default 1 (safe for spinning disks).
	MaxConcurrentVerify int  `yaml:"max_concurrent_verify"`
	StallThresholdMin   int  `yaml:"stall_threshold_min"` // no-progress+no-seed minutes before a demote; default 30
	MaxStalls           int  `yaml:"max_stalls"`          // stalls before pausing; 0/unset → 3 (only JACKUI_DL_MAX_STALLS=0 means never pause)
	AgingStepMin        int  `yaml:"aging_step_min"`      // queue aging: minutes waited per +1 bonus; default 60
	AgingCap            int  `yaml:"aging_cap"`           // ceiling on the aging bonus; default 150
	RotationEnabled     bool `yaml:"rotation_enabled"`    // Phase 2: auto source rotation via Jackett; default false
	// AutoPromoteArr: when on, a completed download created via the Transmission
	// RPC (Sonarr/Radarr) is written straight into SharedDir/<category>/ — the
	// same "completed downloads" tree Transmission uses — so the *arr import it as
	// expected. UI downloads are unaffected. Needs Stream.SharedDir set. Default off.
	AutoPromoteArr bool `yaml:"auto_promote_arr"`
}

// ExternalConfig declares filesystem mounts the user wants browsable from
// the web UI — typical setups: bind-mount an external HDD or NAS share so
// the Local Files page lists what's already on disk.
type ExternalConfig struct {
	Mounts []ExternalMount `yaml:"mounts"`
	// MaxUploadMB caps a single local upload (anti disk-fill DoS). 0 = default.
	MaxUploadMB int `yaml:"max_upload_mb"`
	// LocalReadaheadMB is the read-ahead buffer used when serving/transcoding a
	// file from a local mount. On rclone/Drive mounts a larger aligned read-ahead
	// turns many tiny FUSE Range reads into a few big fetches, smoothing playback.
	// 0 → 16 MiB default. Distinct from Stream.ReadaheadMB (torrent-only).
	LocalReadaheadMB int `yaml:"local_readahead_mb"`
	// LocalCacheGB caps the dedicated cache that pre-fetches whole files from
	// slow mounts (rclone/Drive) to local disk for instant, seekable, EIO-proof
	// playback. LRU eviction keeps it under the cap. 0 → 50 GiB default.
	LocalCacheGB int `yaml:"local_cache_gb"`
	// DisableLocalCache disables whole-file prefetch entirely. It is separate
	// from LocalCacheGB because zero means the existing 50 GiB default.
	DisableLocalCache bool `yaml:"disable_local_cache"`
}

// PlaybackPoint identifies one mounted filesystem behind an edge library.
type PlaybackPoint struct {
	Path   string `yaml:"path"`             // exact mount point inside the container
	Source string `yaml:"source"`           // as in /proc/self/mountinfo, e.g. "gdrive-ro:JackUI"
	FSType string `yaml:"fstype,omitempty"` // default fuse.rclone
}

// ExternalMount is one browsable root of the local-files page.
type ExternalMount struct {
	Name              string `yaml:"name" json:"name"`             // Display name shown in the UI ("External HDD", "NAS")
	PlaybackLibraryID string `yaml:"playback_library_id" json:"-"` // Explicit edge-playback library identifier; never inferred from mount name.
	// PlaybackPoints are the filesystems an edge must find mounted, read-only,
	// before it serves this mount itself (see internal/edgelibrary).
	PlaybackPoints []PlaybackPoint `yaml:"playback_points,omitempty" json:"-"`
	Path           string          `yaml:"path" json:"path"`                  // Absolute path inside the container
	AllowedUsers   []string        `yaml:"allowed_users" json:"allowedUsers"` // Empty = visible to all; otherwise only these usernames
	UserSubpath    bool            `yaml:"user_subpath" json:"userSubpath"`   // When true, each user sees/writes only their own subdir
	// Restricted marks an explicit audience. With it, an empty AllowedUsers frees
	// NOBODY; without it, an empty list keeps the legacy "open to every account".
	Restricted bool `yaml:"restricted,omitempty" json:"restricted,omitempty"`
}

// IsRestricted reports whether the mount has a closed audience (explicit flag or
// the legacy non-empty AllowedUsers list).
func (m ExternalMount) IsRestricted() bool {
	return m.Restricted || len(m.AllowedUsers) > 0
}

// HasRecipients reports whether AllowedUsers names at least one real account.
func (m ExternalMount) HasRecipients() bool {
	for _, u := range m.AllowedUsers {
		if strings.TrimSpace(u) != "" {
			return true
		}
	}
	return false
}

// VisibleTo is the single audience rule for a mount: an open mount is visible to
// everyone; a restricted one only to a named, non-blank username.
func (m ExternalMount) VisibleTo(username string) bool {
	if !m.IsRestricted() {
		return true
	}
	if strings.TrimSpace(username) == "" {
		return false
	}
	for _, u := range m.AllowedUsers {
		if u == username {
			return true
		}
	}
	return false
}

type NotificationsConfig struct {
	NtfyBaseURL       string `yaml:"ntfy_base_url"`      // default https://ntfy.sh
	NtfyDefaultTopic  string `yaml:"ntfy_default_topic"` // used when a watchlist has no override
	NtfyToken         string `yaml:"ntfy_token"`         // access token for protected/self-hosted topics (sent as Authorization: Bearer)
	WatchlistInterval int    `yaml:"watchlist_minutes"`  // poll interval in minutes (default 15)
}

type TMDBConfig struct {
	APIKey     string `yaml:"api_key"`      // empty disables enrichment (no posters)
	OMDbAPIKey string `yaml:"omdb_api_key"` // empty disables real IMDb ratings (falls back to TMDB vote)
}

type AuthConfig struct {
	Enabled       bool      `yaml:"enabled"`        // env default ON; explicit JACKUI_AUTH_ENABLED=0 + escape for dev/LAN
	JWTSecret     string    `yaml:"jwt_secret"`     // HS256 secret; REQUIRED (>=32 bytes) when auth enabled — boot fails otherwise
	AdminUsername string    `yaml:"admin_username"` // bootstrap admin login
	AdminPassword string    `yaml:"admin_password"` // bootstrap admin password (only used on first run)
	OAuth         AuthOAuth `yaml:"oauth"`          // "Sign in with Google" — optional; see AuthOAuth
}

// AuthOAuth configures the Google OIDC login. The linking rule is the same as
// the homelab's Gitea: Google matches an account by E-MAIL; unknown e-mails
// need AutoProvision (opt-in) or they're refused. RedirectURL must match —
// byte for byte — the URI registered in Google Console.
type AuthOAuth struct {
	Enabled        bool     `yaml:"enabled"`         // env JACKUI_OAUTH_ENABLED
	ClientID       string   `yaml:"client_id"`       // env JACKUI_OAUTH_CLIENT_ID
	ClientSecret   string   `yaml:"client_secret"`   // env JACKUI_OAUTH_CLIENT_SECRET
	RedirectURL    string   `yaml:"redirect_url"`    // env JACKUI_OAUTH_REDIRECT_URL (default: BaseURL + /api/auth/oauth/google/callback)
	AutoProvision  bool     `yaml:"auto_provision"`  // env JACKUI_OAUTH_AUTO_PROVISION
	AllowedDomains []string `yaml:"allowed_domains"` // env JACKUI_OAUTH_ALLOWED_DOMAINS (CSV, e.g. "gmail.com,lgldsilva.com.br")
}

type BandwidthSchedule struct {
	TimeRange       string `yaml:"time_range"`        // e.g. "08:00-18:00"
	MaxDownloadRate int64  `yaml:"max_download_rate"` // bytes/sec
	MaxUploadRate   int64  `yaml:"max_upload_rate"`   // bytes/sec
}

type StreamConfig struct {
	DataDir         string `yaml:"data_dir"`         // where torrent pieces are stored
	DownloadDir     string `yaml:"download_dir"`     // where completed downloads are moved (empty = stay in cache)
	SharedDir       string `yaml:"shared_dir"`       // shared library destination for "Promote" (empty = feature disabled)
	IdleMinutes     int    `yaml:"idle_minutes"`     // drop torrent after N min idle (files stay)
	MetadataSeconds int    `yaml:"metadata_seconds"` // metadata fetch timeout
	// ViewerLeaseMinutes bounds how long a player's viewer lease stops the idle
	// reaper after its last renewal (acquire or watched read; 0 = 120,
	// negatives fall back to the default — the TTL cannot be disabled). The
	// frontend releases the lease when the player closes and when the page is
	// hidden for good; a client that dies without sending it (crash, killed
	// mobile app, discarded page) would otherwise pin its torrent against
	// every teardown path until the lease TTL expires and idle eviction can
	// remove the torrent.
	ViewerLeaseMinutes int `yaml:"viewer_lease_minutes"`
	// StopAfterSeconds is how long a stream-only torrent (neither a
	// background download nor a seed to keep — favourites are NOT exempt:
	// they protect the cached data from eviction, they do not keep the
	// torrent active) may linger after its last viewer left: dropped once
	// this many seconds have passed since its last viewer left AND since its
	// last read; a read restarts the count. Until then it keeps downloading
	// and seeding. 0 = 60. Values below 60 are raised to 60 (the read guard).
	// A negative value in the FILE becomes the default and is reported by
	// Warnings (Validate runs before the env-default pass); a negative ENV
	// override is ignored and reported, leaving the file value (or default).
	StopAfterSeconds int `yaml:"stop_after_seconds"`
	MaxCacheGB       int `yaml:"max_cache_gb"` // total cache size cap; 0 = unlimited
	// CacheTTLDays removes cached torrents nobody used for that many days (0 =
	// never). Favourites are kept unless CacheTTLFavorites. Both apply live.
	CacheTTLDays      int  `yaml:"cache_ttl_days"`
	CacheTTLFavorites bool `yaml:"cache_ttl_favorites"`
	// MaxConcurrentTransfers caps simultaneous file move/copy operations (post-
	// download move, Local-tab move); the rest queue FIFO. 0 = default (3). Higher
	// helps cloud/rclone destinations; lower (1-2) is better for a single HDD.
	MaxConcurrentTransfers int `yaml:"max_concurrent_transfers"`
	// TransferConcurrencyMode controls how promote/move copies contend:
	//   "" / "auto" → detect the DESTINATION disk: serialize on HDD (avoids seek
	//                 thrashing), parallelize on SSD/NVMe. (default, recommended)
	//   "serial"    → always one copy at a time (any disk).
	//   "parallel"  → always parallel up to MaxConcurrentTransfers (ignores HDD
	//                 detection; useful for RAID/NVMe-cache where seeks don't hurt).
	// Read LIVE on every promote (UI/yaml change it without a restart).
	TransferConcurrencyMode string              `yaml:"transfer_concurrency_mode"`
	PromoteDirs             []PromoteDir        `yaml:"promote_dirs"` // additional promote destinations (name + path)
	BandwidthSchedules      []BandwidthSchedule `yaml:"bandwidth_schedules"`

	// ── Performance / hardware tuning (0/"" = use default; applied in the streamer) ──
	// Bandwidth: peer caps in bytes/sec; 0 = unlimited. Applied LIVE via
	// Streamer.SetRateLimits (no restart required).
	MaxDownloadRate int64 `yaml:"max_download_rate"`
	MaxUploadRate   int64 `yaml:"max_upload_rate"`
	// ReadaheadMB is the read-ahead buffer per streaming session. 0 → 32.
	// More readahead = smoother playback on slow network/disk, but more RAM per
	// concurrent stream. Applied live (takes effect on the next play).
	ReadaheadMB int `yaml:"readahead_mb"`
	// StorageBackend chooses how pieces are opened on disk: "file" (default,
	// writes directly) or "mmap" (memory-mapped via page cache; faster
	// random-access/seek). Changing it requires a RESTART (anacrolix reads this at construction).
	StorageBackend string `yaml:"storage_backend"`
	// Peer/CPU tuning — all require a RESTART. 0 = anacrolix lib default
	// (conns=50, half-open=25, peersHighWater=500, pieceHashers=2).
	MaxConnsPerTorrent int `yaml:"max_conns_per_torrent"`
	HalfOpenConns      int `yaml:"half_open_conns"`
	PeersHighWater     int `yaml:"peers_high_water"`
	PieceHashers       int `yaml:"piece_hashers"`
	// HLSVODMode controls the finite-VOD (seekbar) path in transcoded HLS:
	// "all" (default: VOD for everyone, including Safari's native HLS), "hlsjs"
	// (VOD only for non-Safari clients — rollback if Safari regresses),
	// "off" (EVENT/live only). Tunable without recompiling; instant rollback
	// by switching back to "hlsjs" or "off".
	// Env: JACKUI_HLS_VOD_MODE. Applied live (takes effect on the next HLS session).
	HLSVODMode string `yaml:"hls_vod_mode"`
	// HLSMediaRenditions enables the EXT-X-MEDIA renditions of the HLS master (Phase 2
	// M2b): alternate audio tracks as TYPE=AUDIO (a/:track) and text subtitles as
	// TYPE=SUBTITLES (sub/:track, WebVTT). DEFAULT false (dark launch):
	// the frontend still needs to migrate to hls.audioTrack (seamless switching, no reload) and
	// be validated in Chrome/Safari before enabling — with false the master keeps the
	// M2a behavior (STREAM-INF multi-resolution only + ?audio via reload).
	// Env: JACKUI_HLS_MEDIA_RENDITIONS (1/true).
	HLSMediaRenditions bool `yaml:"hls_media_renditions"`
	// SeedTrackers lists tracker substrings/hostnames whose torrents should
	// KEEP SEEDING after use (not dropped by the idle reaper or by the
	// end of the stream), instead of the default drop behavior. Matched
	// case-insensitively against the torrent's announce URLs (e.g. "amigos-share").
	// Empty = nothing is kept (current behavior). Applied live via
	// Streamer.SetSeedTrackers. Env: JACKUI_SEED_TRACKERS (CSV).
	SeedTrackers []string `yaml:"seed_trackers"`
}

// StorageBackendFile/Mmap are the valid values of StreamConfig.StorageBackend.
const (
	StorageBackendFile = "file"
	StorageBackendMmap = "mmap"
)

type PromoteDir struct {
	Name string `yaml:"name"`
	Path string `yaml:"path"`
}

// DefaultSubtitlesLanguages is the default comma-separated search language
// list: the config default when default_languages is unset AND the runtime
// fallback used by SubtitlesSearch (single source of truth for both).
const DefaultSubtitlesLanguages = "pt-BR,pt"

// SubtitlesConfig configures the OpenSubtitles client. Only DefaultLanguages,
// AutoFetch and BurnDefault are user-facing (GET/POST /api/settings/subtitles);
// the credentials below must NEVER be serialized to the web (the settings
// handlers build an explicit response struct for that reason).
type SubtitlesConfig struct {
	OpenSubtitlesAPIKey   string `yaml:"opensubtitles_api_key"`
	OpenSubtitlesUsername string `yaml:"opensubtitles_username"`
	OpenSubtitlesPassword string `yaml:"opensubtitles_password"`
	CacheDir              string `yaml:"cache_dir"`
	// DefaultLanguages is the comma-separated language list used by subtitle
	// searches that pass no explicit langs (e.g. "pt-BR,pt"). Casing is
	// preserved; defaults to DefaultSubtitlesLanguages when unset.
	DefaultLanguages string `yaml:"default_languages"`
	// AutoFetch gates the automatic subtitle fetch for played torrents. Defaults
	// to true when the yaml key is absent (see applySubtitlesDefaults) so older
	// config files keep the opt-out feature on.
	AutoFetch bool `yaml:"auto_fetch"`
	// BurnDefault is the pre-selected "burn into video" choice in the player;
	// default false.
	BurnDefault bool `yaml:"burn_default"`
}

type DownloadClient struct {
	ID       string `yaml:"id"`
	Name     string `yaml:"name"`
	Type     string `yaml:"type"` // "qbittorrent" or "transmission"
	URL      string `yaml:"url"`
	Username string `yaml:"username"`
	Password string `yaml:"password"`
	Default  bool   `yaml:"default"`
}

func Load(path string) (*Config, error) {
	// #nosec G304 -- path validated by Browser.ResolvePath (guards traversal/symlink) or derived from hash/internal config
	data, err := os.ReadFile(path)
	if err != nil {
		if os.IsNotExist(err) {
			cfg := defaultConfig()
			// A fresh boot must still honour env overrides (auth, JWT secret, port,
			// …); otherwise the first launch ignores JACKUI_AUTH_ENABLED/JWT_SECRET
			// and initAuth fatals even when they were set correctly. They stay in
			// memory only: the created file holds the defaults.
			if err := applyEnvLayer(cfg); err != nil {
				return nil, err
			}
			if err := cfg.Node.Validate(); err != nil {
				return nil, err
			}
			if err := cfg.Publication.Validate(cfg.Node, cfg.Auth.Enabled); err != nil {
				return nil, err
			}
			if err := cfg.Watch.Validate(); err != nil {
				return nil, err
			}
			cfg.logWarnings()
			if saveErr := cfg.Save(path); saveErr != nil {
				return nil, fmt.Errorf("failed to create default config: %w", saveErr)
			}
			return cfg, nil
		}
		return nil, fmt.Errorf("failed to read config: %w", err)
	}

	var cfg Config
	if err := yaml.Unmarshal(data, &cfg); err != nil {
		return nil, fmt.Errorf("failed to parse config: %w", err)
	}

	if cfg.Port == 0 {
		cfg.Port = 8989
	}

	applySubtitlesDefaults(&cfg, data)
	cfg.fileWarnings = cfg.Validate() // before the env layer applies defaults

	if err := applyEnvLayer(&cfg); err != nil {
		return nil, err
	}
	if err := cfg.Node.Validate(); err != nil {
		return nil, err
	}
	if err := cfg.Publication.Validate(cfg.Node, cfg.Auth.Enabled); err != nil {
		return nil, err
	}
	if err := cfg.Watch.Validate(); err != nil {
		return nil, err
	}
	cfg.logWarnings()

	return &cfg, nil
}

// applySubtitlesDefaults normalizes the subtitles section to its defaults,
// next to the other value defaults applied by Load. DefaultLanguages falls
// back when empty. AutoFetch defaults to ON when the yaml key is ABSENT: a
// plain bool cannot tell "absent" from an explicit false (auto_fetch: false
// must survive a reload), so the raw YAML is probed for the key. BurnDefault's
// default is the zero value and needs no normalization.
func applySubtitlesDefaults(cfg *Config, raw []byte) {
	if cfg.Subtitles.DefaultLanguages == "" {
		cfg.Subtitles.DefaultLanguages = DefaultSubtitlesLanguages
	}
	var probe struct {
		Subtitles struct {
			AutoFetch *bool `yaml:"auto_fetch"`
		} `yaml:"subtitles"`
	}
	if err := yaml.Unmarshal(raw, &probe); err != nil {
		// Unreachable when the full-config unmarshal above succeeded (the probe
		// is a strict subset of it); keep the zero value rather than guessing.
		return
	}
	if probe.Subtitles.AutoFetch == nil {
		cfg.Subtitles.AutoFetch = true
	}
}

func autoSeedChain(cfg *Config) {
	if len(cfg.AI.Chain) == 0 {
		chain := cfg.buildDefaultChain()
		if len(chain) > 0 {
			cfg.AI.Chain = chain
			cfg.AI.Enabled = true
		}
	} else if !cfg.AI.Enabled {
		cfg.AI.Enabled = true
	}
}

func (cfg *Config) buildDefaultChain() []AIChainSlot {
	// This order is a BOOTSTRAP only, NOT a quality ranking — it just lists whatever has
	// credentials. No provider is privileged by position: the benchmark scores every model
	// and AdoptBenchmark reorders the live chain best-first (by composite), so the SCORE
	// decides who runs first, never a hardcoded pick here. (Measured: Groq's llama-3.1-8b
	// beats Gemini on this task by speed at equal accuracy — but that comes out of the
	// benchmark, it isn't wired in.)
	var chain []AIChainSlot
	chain = cfg.appendOpenCodeSlot(chain)
	chain = cfg.appendGroqSlot(chain)
	chain = cfg.appendOpenRouterSlot(chain)
	chain = cfg.appendGoogleSlot(chain)
	chain = cfg.appendOllamaSlots(chain)
	return chain
}

// appendGoogleSlot adds a FREE Gemini model as an available chain slot (its position is
// bootstrap only — the benchmark ranks it; see buildDefaultChain). The pick is dynamic
// within the free set — pickFreeGoogleModel intersects what /models actually serves with
// freeGoogleModels — so it adapts to the account's catalog and NEVER selects a paid model
// (Google's free tier isn't discoverable; see freeGoogleModels). Adds nothing when
// discovery fails or no free model is served (same graceful no-op as the other providers);
// the chain walk + breaker then fall through to the next provider.
func (cfg *Config) appendGoogleSlot(chain []AIChainSlot) []AIChainSlot {
	p, ok := cfg.AI.Providers["google"]
	if !ok || p.APIKey == "" {
		return chain
	}
	if m := pickFreeGoogleModel(fetchModels(p.BaseURL, p.APIKey), cfg.freeModels("google")); m != "" {
		chain = append(chain, AIChainSlot{ID: "google-" + m, Provider: "google", Model: m})
	}
	return chain
}

func (cfg *Config) appendOpenCodeSlot(chain []AIChainSlot) []AIChainSlot {
	p, ok := cfg.AI.Providers["opencode"]
	if !ok || p.APIKey == "" {
		return chain
	}
	models := fetchModels(p.BaseURL, p.APIKey)
	// Prefer a free Zen model; fall through to matchFreeModel (any "-free"). Never
	// default to a paid frontier model (e.g. "big-pickle") — Zen bills credits per
	// call and the default slot is also what the benchmark runs.
	m := pickModel(models, cfg.preferredModels("opencode")...)
	if m != "" {
		chain = append(chain, AIChainSlot{ID: "zen-" + m, Provider: "opencode", Model: m})
	}
	return chain
}

func (cfg *Config) appendGroqSlot(chain []AIChainSlot) []AIChainSlot {
	p, ok := cfg.AI.Providers["groq"]
	if !ok || p.APIKey == "" {
		return chain
	}
	models := fetchModels(p.BaseURL, p.APIKey)
	m := pickModel(models, cfg.preferredModels("groq")...)
	if m != "" {
		chain = append(chain, AIChainSlot{ID: "groq-" + m, Provider: "groq", Model: m})
	}
	return chain
}

func (cfg *Config) appendOpenRouterSlot(chain []AIChainSlot) []AIChainSlot {
	p, ok := cfg.AI.Providers["openrouter"]
	if !ok || p.APIKey == "" {
		return chain
	}
	models := fetchModels(p.BaseURL, p.APIKey)
	m := pickModel(models, cfg.preferredModels("openrouter")...)
	if m != "" {
		chain = append(chain, AIChainSlot{ID: "or-" + m, Provider: "openrouter", Model: m})
	}
	return chain
}

func (cfg *Config) appendOllamaSlots(chain []AIChainSlot) []AIChainSlot {
	p, ok := cfg.AI.Providers["ollama"]
	if !ok || p.BaseURL == "" {
		return chain
	}
	models := fetchModels(p.BaseURL, "")
	// Default prefers models good at instruction-following + JSON on an 8GB Pascal GPU
	// (measured: llama3.1:8b best all-round, gemma3:4b fast+accurate) and avoids reasoning
	// models (qwen3/deepseek-r1) whose <think> burns the maxOutputTokens budget before the
	// JSON. Overridable via the ollama provider's preferred_models. See defaultProviderModels.
	if m := pickModel(models, cfg.preferredModels("ollama")...); m != "" {
		chain = append(chain, AIChainSlot{ID: "ollama-" + m, Provider: "ollama", Model: m})
	}
	for _, m := range models {
		if strings.HasSuffix(m, "-cloud") {
			chain = append(chain, AIChainSlot{ID: "ollama-cloud-" + m, Provider: "ollama", Model: m})
			break
		}
	}
	return chain
}

func defaultConfig() *Config {
	cfg := &Config{}
	cfg.Port = 8989
	cfg.Auth.Enabled = true // fail-closed: a fresh install defaults to auth ON
	cfg.Jackett.URL = "http://localhost:9117"
	cfg.Jackett.APIKey = "YOUR_API_KEY_HERE"
	cfg.Subtitles.DefaultLanguages = DefaultSubtitlesLanguages
	cfg.Subtitles.AutoFetch = true // auto-fetch is opt-out; seeded so the saved file carries the explicit value
	// Credentials intentionally ship EMPTY: seeding the well-known qBittorrent
	// defaults (admin/adminadmin) to disk would put guessable credentials on
	// the filesystem and make a default install trivially hijackable. Fill
	// them in via config.yaml / the UI (see config.yaml.example).
	cfg.DownloadClients = []DownloadClient{
		{
			ID:       "qbit-local",
			Name:     "qBittorrent Local",
			Type:     "qbittorrent",
			URL:      "http://localhost:8080",
			Username: "",
			Password: "",
			Default:  true,
		},
	}
	return cfg
}
