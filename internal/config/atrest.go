package config

import (
	"encoding/base64"
	"errors"
	"os"
	"path/filepath"
	"strings"
)

// AtRestConfig holds the at-rest encryption settings. It is env-only
// (yaml:"-"): the master key must never be written into config.yaml by a
// Settings save, and an operator dropping the variable must actually remove the
// key from the running process's config surface.
type AtRestConfig struct {
	// MasterKey is base64 of exactly 32 bytes. It seals per-user identities and
	// mount scope keys. Losing it means losing every encrypted mount, so it is
	// backed up out of band (docs/ENCRYPTED_MOUNTS.md).
	MasterKey string `yaml:"-" json:"-"`
}

// ErrEncryptionDisable marks a save that would turn encryption off on a mount
// that config.yaml had encrypted. Handlers map it to a 409 instead of the
// generic "config not writable" failure.
var ErrEncryptionDisable = errors.New("encrypted mount cannot be disabled")

// Key decodes the master key. The error names the variable, never the value.
func (a AtRestConfig) Key() ([]byte, error) {
	raw, err := base64.StdEncoding.DecodeString(strings.TrimSpace(a.MasterKey))
	if err != nil || len(raw) != 32 {
		return nil, errors.New("JACKUI_ATREST_MASTER_KEY must be base64 of exactly 32 bytes")
	}
	return raw, nil
}

// Configured reports whether a master key was supplied at all.
func (a AtRestConfig) Configured() bool { return strings.TrimSpace(a.MasterKey) != "" }

// Validate fails closed when a mount is marked encrypted but the master key is
// missing or unusable. It is fatal at boot on purpose: running with encrypted
// mounts and no key would either refuse every read (silent breakage) or, worse,
// tempt a plaintext fallback. encrypted lists the mount names that need the key.
func (a AtRestConfig) Validate(encrypted []string) error {
	if len(encrypted) == 0 {
		return nil
	}
	if !a.Configured() {
		return errors.New("encrypted mounts are configured but JACKUI_ATREST_MASTER_KEY is not set")
	}
	_, err := a.Key()
	return err
}

// EncryptedMountNames lists the mounts marked encrypted, in declaration order.
// It is the input to AtRestConfig.Validate and to the boot status report.
func (c *Config) EncryptedMountNames() []string {
	var names []string
	for _, m := range c.External.Mounts {
		if m.Encrypt {
			names = append(names, m.Name)
		}
	}
	return names
}

// applyAtRestEnv copies the master key from the environment.
func applyAtRestEnv(cfg *Config) {
	if v, ok := os.LookupEnv("JACKUI_ATREST_MASTER_KEY"); ok {
		cfg.AtRest.MasterKey = strings.TrimSpace(v)
	}
}

// applyEncryptedMountsEnv marks the mounts named in JACKUI_ENCRYPTED_MOUNTS
// (CSV) as encrypted, so a container config can encrypt a mount without editing
// config.yaml. Unknown names are reported as warnings, never silently ignored:
// a typo must not look like "encryption did nothing".
func applyEncryptedMountsEnv(cfg *Config) {
	v := strings.TrimSpace(os.Getenv("JACKUI_ENCRYPTED_MOUNTS"))
	if v == "" {
		return
	}
	byName := make(map[string]int, len(cfg.External.Mounts))
	for i, m := range cfg.External.Mounts {
		byName[mountNameKey(m.Name)] = i
	}
	for _, raw := range strings.Split(v, ",") {
		name := strings.TrimSpace(raw)
		if name == "" {
			continue
		}
		i, ok := byName[mountNameKey(name)]
		if !ok {
			recordEnvWarning("JACKUI_ENCRYPTED_MOUNTS", name, "no configured mount has this name")
			continue
		}
		cfg.External.Mounts[i].Encrypt = true
	}
}

// EncryptedMountForPath returns the encrypted mount whose root contains path
// (the deepest one when roots nest). Callers that move or write files use it
// to decide the transform from the PATH alone, so a destination that is not
// addressed by mount name (a promote base, a download directory) still cannot
// receive plaintext.
func EncryptedMountForPath(mounts []ExternalMount, path string) (ExternalMount, bool) {
	clean := absClean(path)
	var best ExternalMount
	bestLen := -1
	for _, m := range mounts {
		if !m.Encrypt || strings.TrimSpace(m.Path) == "" {
			continue
		}
		root := absClean(m.Path)
		if clean != root && !strings.HasPrefix(clean, root+string(filepath.Separator)) {
			continue
		}
		if len(root) > bestLen {
			best, bestLen = m, len(root)
		}
	}
	return best, bestLen >= 0
}

// absClean is filepath.Abs (as local.ResolvePath builds paths) falling back
// to Clean, so a relative mount path still matches the paths it serves.
func absClean(p string) string {
	if a, err := filepath.Abs(p); err == nil {
		return a
	}
	return filepath.Clean(p)
}
