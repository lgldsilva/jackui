package handlers

import (
	"encoding/json"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/lgldsilva/jackui/internal/config"
	"github.com/lgldsilva/jackui/internal/streamer"
)

// anacrolix defaults (v1.61.0) — used as placeholders in the UI when the field
// is 0 ("use the lib default"). Kept here so the UI doesn't have to guess.
// Mirror NewDefaultClientConfig + streamReadaheadDefault.
const (
	defReadaheadMB        = 32
	defMaxConnsPerTorrent = 50
	defHalfOpenConns      = 25
	defPeersHighWater     = 500
	defPieceHashers       = 2
)

type streamSettingsDefaults struct {
	ReadaheadMB        int `json:"readaheadMB"`
	MaxConnsPerTorrent int `json:"maxConnsPerTorrent"`
	HalfOpenConns      int `json:"halfOpenConns"`
	PeersHighWater     int `json:"peersHighWater"`
	PieceHashers       int `json:"pieceHashers"`
}

type streamSettingsBody struct {
	MaxDownloadRate    int64  `json:"maxDownloadRate"` // bytes/seg, 0=ilimitado
	MaxUploadRate      int64  `json:"maxUploadRate"`
	ReadaheadMB        int    `json:"readaheadMB"`
	StorageBackend     string `json:"storageBackend"`
	MaxConnsPerTorrent int    `json:"maxConnsPerTorrent"`
	HalfOpenConns      int    `json:"halfOpenConns"`
	PeersHighWater     int    `json:"peersHighWater"`
	PieceHashers       int    `json:"pieceHashers"`
	MaxCacheGB         int    `json:"maxCacheGB"`
	// CacheTTLDays expires cached torrents unused for that long (0 = never);
	// CacheTTLFavorites includes the favourites. Applied live.
	CacheTTLDays      int  `json:"cacheTTLDays"`
	CacheTTLFavorites bool `json:"cacheTTLFavorites"`
	// SeedTrackers: substrings of announce URLs whose torrents keep
	// seeding after use (e.g. "amigos-share"). Applied live, no restart.
	SeedTrackers []string `json:"seedTrackers"`
	// HLSMediaRenditions wires the EXT-X-MEDIA renditions (audio/subtitle) into the
	// HLS master (Phase 2 M2b). Applied live (the handler reads it on the next play). ⚠ with ON,
	// the in-app audio selector regresses on hls.js (Chrome/Firefox) until the front
	// migrates to hls.audioTrack — native Safari uses its own menu.
	HLSMediaRenditions bool `json:"hlsMediaRenditions"`
}

type streamSettingsResponse struct {
	streamSettingsBody
	RateLimits rateLimitsView         `json:"rateLimits"`
	Defaults   streamSettingsDefaults `json:"defaults"`
}

// streamSettingsOf copies the persisted settings verbatim — never the live rate
// limits, which carry a scheduled window's cap while one is active.
func streamSettingsOf(st *config.StreamConfig) streamSettingsBody {
	return streamSettingsBody{
		MaxDownloadRate:    st.MaxDownloadRate,
		MaxUploadRate:      st.MaxUploadRate,
		ReadaheadMB:        st.ReadaheadMB,
		StorageBackend:     st.StorageBackend,
		MaxConnsPerTorrent: st.MaxConnsPerTorrent,
		HalfOpenConns:      st.HalfOpenConns,
		PeersHighWater:     st.PeersHighWater,
		PieceHashers:       st.PieceHashers,
		MaxCacheGB:         st.MaxCacheGB,
		CacheTTLDays:       st.CacheTTLDays,
		CacheTTLFavorites:  st.CacheTTLFavorites,
		SeedTrackers:       st.SeedTrackers,
		HLSMediaRenditions: st.HLSMediaRenditions,
	}
}

// streamSettingsBase is what a request body is decoded over, so a field it omits
// keeps its value. A hand-edited config.yaml may hold out-of-range numbers, which
// the streamer treats as unset or clamps: they are normalized the same way, or
// they would refuse every request that does not mention them. The tracker list is
// cloned because decoding writes into the slice it is given.
func streamSettingsBase(st *config.StreamConfig) streamSettingsBody {
	b := streamSettingsOf(st)
	limits := streamer.ResolveBandwidth(*st, time.Now())
	b.MaxDownloadRate, b.MaxUploadRate = limits.BaseDown, limits.BaseUp
	for _, n := range []*int{&b.ReadaheadMB, &b.MaxConnsPerTorrent, &b.HalfOpenConns, &b.PeersHighWater, &b.PieceHashers, &b.MaxCacheGB} {
		*n = max(*n, 0)
	}
	b.CacheTTLDays = min(max(b.CacheTTLDays, 0), streamer.MaxCacheTTLDays)
	b.SeedTrackers = slices.Clone(b.SeedTrackers)
	return b
}

func defaultStreamSettings() streamSettingsDefaults {
	return streamSettingsDefaults{
		ReadaheadMB:        defReadaheadMB,
		MaxConnsPerTorrent: defMaxConnsPerTorrent,
		HalfOpenConns:      defHalfOpenConns,
		PeersHighWater:     defPeersHighWater,
		PieceHashers:       defPieceHashers,
	}
}

// StreamGetSettings handles GET /api/stream/settings — the persisted values +
// defaults. maxDownloadRate/maxUploadRate are the BASE caps; rateLimits adds the
// ones in force.
func StreamGetSettings(cfg *config.Config) gin.HandlerFunc {
	return func(c *gin.Context) {
		st := cfg.StreamSnapshot()
		body := streamSettingsOf(&st)
		limits := newRateLimitsView(streamer.ResolveBandwidth(st, time.Now()))
		body.MaxDownloadRate, body.MaxUploadRate = limits.Down, limits.Up
		c.JSON(http.StatusOK, streamSettingsResponse{
			streamSettingsBody: body,
			RateLimits:         limits,
			Defaults:           defaultStreamSettings(),
		})
	}
}

// validateStreamSettings returns an error message (empty = ok). Rejects
// negatives and a backend outside {file,mmap}.
func validateStreamSettings(b *streamSettingsBody) string {
	if !validRate(b.MaxDownloadRate) || !validRate(b.MaxUploadRate) {
		return errRateLimitRange.Error()
	}
	negInt := b.ReadaheadMB < 0 || b.MaxConnsPerTorrent < 0 || b.HalfOpenConns < 0 ||
		b.PeersHighWater < 0 || b.PieceHashers < 0 || b.MaxCacheGB < 0
	if negInt {
		return "numeric values must be >= 0"
	}
	if b.CacheTTLDays < 0 || b.CacheTTLDays > streamer.MaxCacheTTLDays {
		return "cacheTTLDays must be between 0 and " + strconv.Itoa(streamer.MaxCacheTTLDays)
	}
	if b.StorageBackend != config.StorageBackendFile && b.StorageBackend != config.StorageBackendMmap {
		return "invalid storageBackend (use \"file\" or \"mmap\")"
	}
	return ""
}

// cleanSeedTrackers trims entries and drops empties so a stray blank line in the
// UI textarea doesn't persist as an empty (match-everything) tracker substring.
func cleanSeedTrackers(in []string) []string {
	var out []string
	for _, t := range in {
		if s := strings.TrimSpace(t); s != "" {
			out = append(out, s)
		}
	}
	return out
}

// streamRestartRequired tells whether the change requires a process restart: fields
// read only at anacrolix client construction (storage/conns/peers/hashers) or the cache
// cap (s.cfg is copied at boot). Compares the request against the config the process
// booted with: undoing an unapplied change needs no restart, and a later save of
// something else does not make a pending one go away.
func streamRestartRequired(old config.StreamConfig, b *streamSettingsBody) bool {
	return b.StorageBackend != old.StorageBackend ||
		b.MaxConnsPerTorrent != old.MaxConnsPerTorrent ||
		b.HalfOpenConns != old.HalfOpenConns ||
		b.PeersHighWater != old.PeersHighWater ||
		b.PieceHashers != old.PieceHashers ||
		b.MaxCacheGB != old.MaxCacheGB
}

func applyStreamSettings(st *config.StreamConfig, b *streamSettingsBody) {
	st.MaxDownloadRate = b.MaxDownloadRate
	st.MaxUploadRate = b.MaxUploadRate
	st.ReadaheadMB = b.ReadaheadMB
	st.StorageBackend = b.StorageBackend
	st.MaxConnsPerTorrent = b.MaxConnsPerTorrent
	st.HalfOpenConns = b.HalfOpenConns
	st.PeersHighWater = b.PeersHighWater
	st.PieceHashers = b.PieceHashers
	st.MaxCacheGB = b.MaxCacheGB
	st.CacheTTLDays = b.CacheTTLDays
	st.CacheTTLFavorites = b.CacheTTLFavorites
	st.SeedTrackers = b.SeedTrackers
	st.HLSMediaRenditions = b.HLSMediaRenditions
}

// StreamUpdateSettings handles PUT /api/stream/settings (AdminOnly). An omitted
// (or null) field keeps its value. Validates, persists to config.yaml, applies
// live whatever it can (rate limits + readahead + cache TTL + seed trackers) and returns
// {restartRequired} for what only takes effect after a restart.
func StreamUpdateSettings(cfg *config.Config, configPath string, s *streamer.Streamer) gin.HandlerFunc {
	saver := streamSettingsSaver{cfg: cfg, path: configPath, s: s}
	boot := cfg.StreamSnapshot()
	return func(c *gin.Context) {
		raw, err := c.GetRawData()
		if err != nil {
			respondSettingsError(c, errInvalidSettingsBody)
			return
		}
		saved, limits, err := saver.saveSettings(raw)
		if err != nil {
			respondSettingsError(c, err)
			return
		}
		c.JSON(http.StatusOK, gin.H{
			"message":         "settings saved",
			"restartRequired": streamRestartRequired(boot, &saved),
			"rateLimits":      limits,
		})
	}
}

// saveSettings applies a PUT body to the stream section and returns the values
// it now holds.
func (p streamSettingsSaver) saveSettings(raw []byte) (streamSettingsBody, rateLimitsView, error) {
	defer config.LockSettings()()
	st := p.cfg.StreamSnapshot()
	b := streamSettingsBase(&st)
	if json.Unmarshal(raw, &b) != nil {
		return b, rateLimitsView{}, errInvalidSettingsBody
	}
	if msg := validateStreamSettings(&b); msg != "" {
		return b, rateLimitsView{}, &settingsError{msg: msg}
	}
	b.SeedTrackers = cleanSeedTrackers(b.SeedTrackers)
	var limits rateLimitsView
	save := func() error {
		var err error
		limits, err = p.persistStream(&b)
		return err
	}
	// An edge never applies seed trackers, including on a settings update.
	var err error
	if p.s != nil && !p.cfg.IsEdge() {
		err = p.s.SaveSeedTrackers(b.SeedTrackers, save)
	} else {
		err = save()
	}
	if err == nil && p.s != nil {
		p.s.SetStreamReadahead(b.ReadaheadMB)
		p.s.SetCacheTTL(b.CacheTTLDays, b.CacheTTLFavorites)
	}
	return b, limits, err
}

func (p streamSettingsSaver) persistStream(b *streamSettingsBody) (rateLimitsView, error) {
	return p.save(func(st *config.StreamConfig) func(*config.StreamConfig) {
		old := streamSettingsOf(st)
		applyStreamSettings(st, b)
		return func(st *config.StreamConfig) { applyStreamSettings(st, &old) }
	})
}
