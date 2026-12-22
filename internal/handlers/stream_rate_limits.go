package handlers

import (
	"errors"
	"fmt"
	"net/http"
	"sync"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/lgldsilva/jackui/internal/config"
	"github.com/lgldsilva/jackui/internal/handlers/httpshared"
	"github.com/lgldsilva/jackui/internal/streamer"
)

var errRateLimitRange = fmt.Errorf("rate limits must be between 0 (unlimited) and %d bytes/s", streamer.MaxRateLimit)

func validRate(bps int64) bool { return bps >= 0 && bps <= streamer.MaxRateLimit }

// rateLimitsView is the API shape of the global caps in bytes/sec, 0 = unlimited.
// Down/Up are the base the user configured; Effective* are the ones in force.
type rateLimitsView struct {
	Down          int64 `json:"down"`
	Up            int64 `json:"up"`
	EffectiveDown int64 `json:"effectiveDown"`
	EffectiveUp   int64 `json:"effectiveUp"`
	// Window is the active schedule's time range; absent when none is active.
	Window string `json:"window,omitempty"`
	// EnvManaged lists the directions ("down", "up") an env var sets again on
	// the next restart, whatever is saved here.
	EnvManaged []string `json:"envManaged,omitempty"`
}

func newRateLimitsView(b streamer.Bandwidth) rateLimitsView {
	v := rateLimitsView{
		Down: b.BaseDown, Up: b.BaseUp,
		EffectiveDown: b.Down, EffectiveUp: b.Up,
		Window: b.Window,
	}
	down, up := config.StreamRateEnvManaged()
	if down {
		v.EnvManaged = append(v.EnvManaged, "down")
	}
	if up {
		v.EnvManaged = append(v.EnvManaged, "up")
	}
	return v
}

func currentRateLimits(cfg *config.Config) rateLimitsView {
	return newRateLimitsView(streamer.ResolveBandwidth(cfg.StreamSnapshot(), time.Now()))
}

// streamSaveMu serializes update → Save → rollback/apply of the stream section:
// interleaved, one request's rollback could undo another's successful save, or
// a value that is about to be rolled back could reach the live limiters.
var streamSaveMu sync.Mutex

// streamSettingsSaver persists changes to the stream section of config.yaml.
type streamSettingsSaver struct {
	cfg  *config.Config
	path string
	s    *streamer.Streamer // nil when streaming is unavailable
}

// save runs mutate on the live stream section, persists it and applies the
// resulting bandwidth. mutate returns how to undo its own changes, used when the
// save fails: a value that is not on disk must not stay in memory, where the
// scheduler or the next save would pick it up.
func (p streamSettingsSaver) save(mutate func(*config.StreamConfig) (undo func(*config.StreamConfig))) (rateLimitsView, error) {
	streamSaveMu.Lock()
	defer streamSaveMu.Unlock()
	var undo func(*config.StreamConfig)
	p.cfg.Update(func(c *config.Config) { undo = mutate(&c.Stream) })
	if err := p.cfg.Save(p.path); err != nil {
		p.cfg.Update(func(c *config.Config) { undo(&c.Stream) })
		return rateLimitsView{}, err
	}
	if p.s != nil {
		p.s.ApplyBandwidth(p.cfg, time.Now())
	}
	return currentRateLimits(p.cfg), nil
}

// saveRates persists new base caps (a nil direction keeps its value). A scheduled
// window that is active stays in force until it ends.
func (p streamSettingsSaver) saveRates(down, up *int64) (rateLimitsView, error) {
	if (down != nil && !validRate(*down)) || (up != nil && !validRate(*up)) {
		return rateLimitsView{}, errRateLimitRange
	}
	if down == nil && up == nil {
		return currentRateLimits(p.cfg), nil
	}
	return p.save(func(st *config.StreamConfig) func(*config.StreamConfig) {
		oldDown, oldUp := st.MaxDownloadRate, st.MaxUploadRate
		if down != nil {
			st.MaxDownloadRate = *down
		}
		if up != nil {
			st.MaxUploadRate = *up
		}
		return func(st *config.StreamConfig) { st.MaxDownloadRate, st.MaxUploadRate = oldDown, oldUp }
	})
}

// RateLimitSaver is saveRates for callers outside the web API (Transmission RPC).
func RateLimitSaver(cfg *config.Config, configPath string, s *streamer.Streamer) func(down, up *int64) error {
	p := streamSettingsSaver{cfg: cfg, path: configPath, s: s}
	return func(down, up *int64) error {
		_, err := p.saveRates(down, up)
		return err
	}
}

// StreamGetLimits handles GET /api/stream/limits — base and effective caps.
func StreamGetLimits(cfg *config.Config) gin.HandlerFunc {
	return func(c *gin.Context) {
		c.JSON(http.StatusOK, currentRateLimits(cfg))
	}
}

// StreamSetLimits handles POST /api/stream/limits (AdminOnly) — body {down, up}
// in bytes/sec; an omitted direction keeps its value. Persists to config.yaml.
func StreamSetLimits(cfg *config.Config, configPath string, s *streamer.Streamer) gin.HandlerFunc {
	p := streamSettingsSaver{cfg: cfg, path: configPath, s: s}
	return func(c *gin.Context) {
		var req struct {
			Down *int64 `json:"down"`
			Up   *int64 `json:"up"`
		}
		if err := c.ShouldBindJSON(&req); err != nil {
			httpshared.RespondError(c, http.StatusBadRequest, err)
			return
		}
		limits, err := p.saveRates(req.Down, req.Up)
		switch {
		case errors.Is(err, errRateLimitRange):
			httpshared.RespondError(c, http.StatusBadRequest, err)
		case err != nil:
			httpshared.RespondErrorMessage(c, http.StatusInternalServerError, "failed to save config: "+err.Error())
		default:
			c.JSON(http.StatusOK, limits)
		}
	}
}
