package handlers

import (
	"encoding/json"
	"fmt"
	"maps"
	"net/http"
	"slices"

	"github.com/gin-gonic/gin"

	"github.com/lgldsilva/jackui/internal/config"
	"github.com/lgldsilva/jackui/internal/streamer"
)

// Preferences serves /api/preferences: the settings declared in preferences,
// read together and changed one key at a time.
type Preferences struct {
	cfg  *config.Config
	path string
	s    *streamer.Streamer // nil when streaming is unavailable
	// boot holds the sections as the process started with them.
	boot config.Config
}

// NewPreferences must run at boot, before anything can change cfg: it records
// the values in force until the next restart.
func NewPreferences(cfg *config.Config, configPath string, s *streamer.Streamer) *Preferences {
	return &Preferences{cfg: cfg, path: configPath, s: s, boot: settingsSnapshot(cfg)}
}

// settingsSnapshot copies the sections preferences point into.
func settingsSnapshot(cfg *config.Config) config.Config {
	return config.Config{Stream: cfg.StreamSnapshot(), DownloadsQueue: cfg.DownloadsQueueSnapshot()}
}

type preferenceView struct {
	Group   string   `json:"group"`
	Type    string   `json:"type"`
	Min     *int64   `json:"min,omitempty"`
	Max     *int64   `json:"max,omitempty"`
	Options []string `json:"options,omitempty"`
	Saved   any      `json:"saved"`
	InForce any      `json:"inForce"`
	Default any      `json:"default"`
	// RestartRequired is a property of the key; RestartPending tells whether the
	// saved value is waiting for one.
	RestartRequired bool `json:"restartRequired"`
	RestartPending  bool `json:"restartPending"`
	// EnvManaged names the env var that sets the key again on the next restart.
	EnvManaged string `json:"envManaged,omitempty"`
}

type preferencesResponse struct {
	RestartPending bool                      `json:"restartPending"`
	Preferences    map[string]preferenceView `json:"preferences"`
}

// Get handles GET /api/preferences (AdminOnly).
func (p *Preferences) Get(c *gin.Context) { c.JSON(http.StatusOK, p.view()) }

// Patch handles PATCH /api/preferences (AdminOnly): a JSON object with only the
// keys to change. One invalid key refuses the whole request.
func (p *Preferences) Patch(c *gin.Context) {
	raw, err := c.GetRawData()
	var body map[string]json.RawMessage
	if err != nil || json.Unmarshal(raw, &body) != nil || body == nil {
		respondSettingsError(c, &settingsError{msg: "request body must be a JSON object of preferences"})
		return
	}
	resp, err := p.patch(body)
	if err != nil {
		respondSettingsError(c, err)
		return
	}
	c.JSON(http.StatusOK, resp)
}

const seedTrackersKey = "seedTrackers"

type preferenceChange struct {
	pref  *preference
	value any
}

func (p *Preferences) patch(body map[string]json.RawMessage) (preferencesResponse, error) {
	defer config.LockSettings()()
	changes, err := p.changes(body)
	if err != nil {
		return preferencesResponse{}, err
	}
	if len(changes) > 0 {
		if err := p.save(changes); err != nil {
			return preferencesResponse{}, err
		}
	}
	return p.view(), nil
}

// changes validates the whole body and returns the keys whose value differs.
func (p *Preferences) changes(body map[string]json.RawMessage) ([]preferenceChange, error) {
	current := settingsSnapshot(p.cfg)
	unknown := maps.Clone(body)
	var out []preferenceChange
	for i := range preferences {
		pref := &preferences[i]
		raw, sent := body[pref.key]
		if !sent {
			continue
		}
		delete(unknown, pref.key)
		if !p.available(pref) {
			return nil, &settingsError{pref.key, "can only be changed on the primary node"}
		}
		value, err := pref.decode(raw, pref.get(&current))
		if err != nil {
			return nil, err
		}
		if !sameValue(value, pref.get(&current)) {
			out = append(out, preferenceChange{pref, value})
		}
	}
	if len(unknown) > 0 {
		return nil, unknownPreference(slices.Min(slices.Collect(maps.Keys(unknown))))
	}
	return out, nil
}

func unknownPreference(key string) error {
	// The key is the client's own text: bound what is echoed back.
	return &settingsError{fmt.Sprintf("%.64s", key), "unknown preference"}
}

func (p *Preferences) save(changes []preferenceChange) error {
	if p.s != nil {
		for _, ch := range changes {
			if ch.pref.key == seedTrackersKey {
				return p.s.SaveSeedTrackers(ch.value.([]string), func() error { return p.persist(changes) })
			}
		}
	}
	return p.persist(changes)
}

func (p *Preferences) persist(changes []preferenceChange) error {
	err := p.cfg.UpdateAndSave(p.path, func(c *config.Config) func(*config.Config) {
		undo := make([]func(), len(changes))
		for i, ch := range changes {
			undo[i] = ch.pref.set(c, ch.value)
		}
		return func(*config.Config) {
			for _, restore := range undo {
				restore()
			}
		}
	})
	if err != nil || p.s == nil {
		return err
	}
	for _, ch := range changes {
		if ch.pref.apply != nil {
			ch.pref.apply(p.cfg, p.s)
		}
	}
	return nil
}

// available reports whether this node owns the key.
func (p *Preferences) available(pref *preference) bool { return !pref.primaryOnly || !p.cfg.IsEdge() }

func (p *Preferences) view() preferencesResponse {
	now := settingsSnapshot(p.cfg)
	resp := preferencesResponse{Preferences: make(map[string]preferenceView, len(preferences))}
	for i := range preferences {
		pref := &preferences[i]
		if !p.available(pref) {
			continue
		}
		v := p.viewOf(pref, &now)
		resp.Preferences[pref.key] = v
		resp.RestartPending = resp.RestartPending || v.RestartPending
	}
	return resp
}

func (p *Preferences) viewOf(pref *preference, now *config.Config) preferenceView {
	v := preferenceView{
		Group: pref.group, Type: pref.typeName(), Options: pref.options,
		Saved: pref.get(now), InForce: p.inForce(pref, now), Default: pref.def,
		RestartRequired: pref.restart,
	}
	v.RestartPending = pref.restart && !sameValue(v.Saved, pref.get(&p.boot))
	if v.Type == "integer" {
		lo, hi := pref.min, pref.maxInt()
		v.Min, v.Max = &lo, &hi
	}
	if pref.env != "" && pref.envManaged(pref.env) {
		v.EnvManaged = pref.env
	}
	return v
}

func (p *Preferences) inForce(pref *preference, now *config.Config) any {
	if pref.effective != nil {
		return pref.effective(&now.Stream)
	}
	if pref.restart {
		now = &p.boot
	}
	v := pref.get(now)
	if n, ok := v.(int64); ok && pref.zeroIsDefault && n <= 0 {
		return pref.def
	}
	return v
}
