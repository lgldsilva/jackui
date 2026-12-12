package config

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strings"

	"github.com/lgldsilva/jackui/internal/nodelease"
)

// WatchConfig is the watch folder (issue #392): .torrent/.magnet files
// dropped under <Root>/torrents/<alias>/ are added for Owner. Env-only and
// off by default; it runs on the primary only.
type WatchConfig struct {
	Enabled bool
	// Root holds the torrents/ folder (operator-created: a missing one —
	// e.g. a share that is not mounted — means "nothing to scan").
	Root string
	// IntervalSec is the polling period (0: the default).
	IntervalSec int
	// Owner is the username the added items belong to.
	Owner string
	// AliasesJSON maps each first-level folder to its destination (see
	// WatchAlias); parsed by Aliases.
	AliasesJSON string
}

// WatchAlias is one first-level folder of torrents/. Kind "local" adds a
// whole-torrent download under Base[/Subdir] (Base must be one of the
// owner's download destinations); kind "drive" publishes the whole torrent
// to the Drive destination (Account, Destination) on Node ("" = this node).
type WatchAlias struct {
	Kind        string `json:"kind"`
	Base        string `json:"base,omitempty"`
	Subdir      string `json:"subdir,omitempty"`
	Account     string `json:"account,omitempty"`
	Destination string `json:"destination,omitempty"`
	Node        string `json:"node,omitempty"`
}

const (
	WatchKindLocal          = "local"
	WatchKindDrive          = "drive"
	defaultWatchIntervalSec = 30
	minWatchIntervalSec     = 5
	maxWatchAliases         = 32
)

var watchAliasName = regexp.MustCompile(`^[a-z0-9][a-z0-9-]{0,31}$`)

func applyWatchEnv(cfg *Config) {
	w := &cfg.Watch
	if b, ok := envBool("JACKUI_WATCH_ENABLED"); ok {
		w.Enabled = b
	}
	if n, ok := envInt("JACKUI_WATCH_INTERVAL"); ok {
		w.IntervalSec = n
	}
	for env, dst := range map[string]*string{
		"JACKUI_WATCH_ROOT":    &w.Root,
		"JACKUI_WATCH_OWNER":   &w.Owner,
		"JACKUI_WATCH_ALIASES": &w.AliasesJSON,
	} {
		if v := strings.TrimSpace(os.Getenv(env)); v != "" {
			*dst = v
		}
	}
}

// Interval is the polling period in seconds.
func (w WatchConfig) Interval() int {
	if w.IntervalSec <= 0 {
		return defaultWatchIntervalSec
	}
	return w.IntervalSec
}

// Validate refuses an enabled watch folder that cannot run safely. Errors
// name the variable or alias, never a value.
func (w WatchConfig) Validate() error {
	if !w.Enabled {
		return nil
	}
	switch {
	case !filepath.IsAbs(w.Root) || filepath.Clean(w.Root) != w.Root:
		return errors.New("JACKUI_WATCH_ROOT must be an absolute, clean path")
	case blank(w.Owner):
		return errors.New("JACKUI_WATCH_OWNER is required")
	case w.IntervalSec != 0 && w.IntervalSec < minWatchIntervalSec:
		return fmt.Errorf("JACKUI_WATCH_INTERVAL must be at least %d seconds", minWatchIntervalSec)
	}
	_, err := w.Aliases()
	return err
}

// Aliases parses and checks AliasesJSON.
func (w WatchConfig) Aliases() (map[string]WatchAlias, error) {
	dec := json.NewDecoder(bytes.NewReader([]byte(w.AliasesJSON)))
	dec.DisallowUnknownFields()
	var out map[string]WatchAlias
	if err := dec.Decode(&out); err != nil {
		return nil, errors.New("JACKUI_WATCH_ALIASES must be a JSON object of aliases")
	}
	if len(out) == 0 || len(out) > maxWatchAliases {
		return nil, fmt.Errorf("JACKUI_WATCH_ALIASES must define 1 to %d aliases", maxWatchAliases)
	}
	for name, a := range out {
		if !watchAliasName.MatchString(name) {
			return nil, errors.New("JACKUI_WATCH_ALIASES: alias names are lowercase letters, digits and '-' (not starting with '_')")
		}
		if err := a.validate(); err != nil {
			return nil, fmt.Errorf("JACKUI_WATCH_ALIASES: alias %q: %w", name, err)
		}
	}
	return out, nil
}

func (a WatchAlias) validate() error {
	switch a.Kind {
	case WatchKindLocal:
		switch {
		case !filepath.IsAbs(a.Base) || filepath.Clean(a.Base) != a.Base:
			return errors.New("a local alias needs an absolute, clean base")
		case a.Account != "" || a.Destination != "" || a.Node != "":
			return errors.New("a local alias takes no account, destination or node")
		case a.Subdir != "" && !cleanRelative(a.Subdir):
			return errors.New("subdir must be a clean relative path")
		}
	case WatchKindDrive:
		switch {
		case blank(a.Account) || blank(a.Destination):
			return errors.New("a drive alias needs an account and a destination")
		case a.Base != "" || a.Subdir != "":
			return errors.New("a drive alias takes no base or subdir")
		case a.Node != "" && !nodelease.ValidNodeID(a.Node):
			return errors.New("node must be lowercase letters, digits and '-'")
		}
	default:
		return errors.New(`kind must be "local" or "drive"`)
	}
	return nil
}

func cleanRelative(p string) bool {
	return !filepath.IsAbs(p) && filepath.Clean(p) == p && p != "." && !strings.HasPrefix(p, "..")
}
