package config

import (
	"fmt"
	"os"
	"strconv"
	"sync"

	"gopkg.in/yaml.v3"
)

// persistState keeps the "file layer" apart from the "effective layer". Load
// overlays environment variables (and a few derived values, such as the
// auto-seeded AI chain) on top of config.yaml; marshalling that merged struct
// would copy env-only secrets — JWT secret, DB DSN, API keys — into the file.
//
// Both snapshots are yaml trees: file is what config.yaml holds, effective is
// the in-memory config as of the last Load/Save. Save writes file plus only the
// values that CHANGED since effective, so anything still equal to what
// Load produced keeps its on-disk value. Guarded by saveMu.
type persistState struct {
	file      *yaml.Node
	effective *yaml.Node
}

// saveMu serializes Save end to end (marshal → write → snapshot refresh), so
// two concurrent settings saves cannot leave the older state on disk.
var saveMu sync.Mutex

// applyEnvLayer overlays the environment on a config that so far holds only
// file values, remembering both layers so Save never writes the env one back.
func applyEnvLayer(cfg *Config) error {
	for _, name := range []string{"JACKUI_DISABLE_LOCAL_CACHE", "JACKUI_EDGE_LOCAL_PLAYBACK"} {
		if v, ok := os.LookupEnv(name); ok {
			if _, err := strconv.ParseBool(v); err != nil {
				return fmt.Errorf("invalid %s %q: expected true or false", name, v)
			}
		}
	}
	file, err := toNode(cfg)
	if err != nil {
		return fmt.Errorf("failed to snapshot config: %w", err)
	}
	cfg.envWarnings = applyEnvOverridesCollecting(cfg)
	effective, err := toNode(cfg)
	if err != nil {
		return fmt.Errorf("failed to snapshot config: %w", err)
	}
	cfg.persist = &persistState{file: file, effective: effective}
	return nil
}

// toNode encodes the config as a yaml tree. A variable so tests can make the
// encode fail (a real Config always encodes).
var toNode = func(c *Config) (*yaml.Node, error) {
	var n yaml.Node
	if err := n.Encode(c); err != nil {
		return nil, err
	}
	return &n, nil
}

// refuseEncryptionDisableLocked refuses a save that turns encryption off on a
// mount config.yaml had encrypted: the files stay encrypted, so flipping the
// flag would hide them (spec FR-003). Matching is by name OR by path, so a
// rename that keeps encryption on saves normally while a rename that disables
// it (or a new plaintext mount over the same path) is refused. Caller holds
// cfgMu read lock.
func (c *Config) refuseEncryptionDisableLocked() error {
	if c.persist == nil || c.persist.file == nil {
		return nil
	}
	var onDisk struct {
		External struct {
			Mounts []ExternalMount `yaml:"mounts"`
		} `yaml:"external"`
	}
	if err := c.persist.file.Decode(&onDisk); err != nil {
		return nil // not a shape we wrote; Save's own merge handles it
	}
	for _, old := range onDisk.External.Mounts {
		if !old.Encrypt {
			continue
		}
		if err := c.refuseEncryptedMountChangeLocked(old); err != nil {
			return err
		}
	}
	return nil
}

// refuseEncryptedMountChangeLocked checks one mount config.yaml had encrypted
// against the in-memory mounts: every match must keep encryption on, and at
// least one must exist. Caller holds cfgMu read lock.
func (c *Config) refuseEncryptedMountChangeLocked(old ExternalMount) error {
	found := false
	for _, cur := range c.External.Mounts {
		// A rename keeps the same identity through its path, and still counts
		// as configured so it is not mistaken for a removal.
		if cur.Name != old.Name && mountPathKey(cur.Path) != mountPathKey(old.Path) {
			continue
		}
		found = true
		if cur.Encrypt {
			continue
		}
		return fmt.Errorf("%w: mount %q; migrate its files back before disabling encryption", ErrEncryptionDisable, old.Name)
	}
	// Removing the row would allow re-adding the same path as plaintext on a
	// later save. Until the scope table can answer this durably (T022), a
	// configured encrypted mount can only be renamed, not removed.
	if !found {
		return fmt.Errorf("%w: mount %q cannot be removed; rename it (keeping encryption) or migrate first", ErrEncryptionDisable, old.Name)
	}
	return nil
}

// Save persists the config to path. A Config obtained from Load never writes
// env-sourced values (see persistState); one built in code is written as is.
func (c *Config) Save(path string) error {
	saveMu.Lock()
	defer saveMu.Unlock()

	// Encode under the read lock: any settings handler may Save concurrently
	// with another handler's Update, and the tree must never be built from a
	// half-written section.
	cfgMu.RLock()
	if err := c.refuseEncryptionDisableLocked(); err != nil {
		cfgMu.RUnlock()
		return err
	}
	cur, err := toNode(c)
	cfgMu.RUnlock()
	if err != nil {
		return fmt.Errorf("failed to marshal config: %w", err)
	}
	out := cur
	if c.persist != nil {
		out = mergeFileLayer(cur, c.persist.effective, c.persist.file)
	}
	data, err := yaml.Marshal(out)
	if err != nil {
		return fmt.Errorf("failed to marshal config: %w", err)
	}

	// 0600: config.yaml holds credentials (JWT secret, SMTP and download-client
	// passwords, AI API keys) — nothing else on the host needs to read it.
	if err := writeFileAtomic(path, data, 0600); err != nil {
		return fmt.Errorf("failed to write config: %w", err)
	}
	if c.persist != nil {
		c.persist.file, c.persist.effective = out, cur
	}
	return nil
}

// mergeFileLayer returns what to persist for cur: mappings are merged key by
// key; any other value (scalar or list) that still equals effective keeps the
// file's value — nil when the file has none, which drops the key.
func mergeFileLayer(cur, effective, file *yaml.Node) *yaml.Node {
	if effective == nil {
		return cur
	}
	if cur.Kind != yaml.MappingNode || effective.Kind != yaml.MappingNode {
		if sameNode(cur, effective) {
			return file
		}
		return cur
	}
	out := &yaml.Node{Kind: yaml.MappingNode, Tag: cur.Tag}
	for i := 0; i+1 < len(cur.Content); i += 2 {
		key := cur.Content[i]
		v := mergeFileLayer(cur.Content[i+1], mapValue(effective, key.Value), mapValue(file, key.Value))
		if v != nil {
			out.Content = append(out.Content, key, v)
		}
	}
	if len(out.Content) == 0 && file == nil {
		return nil
	}
	return out
}

// mapValue returns the value stored under key in a mapping node, or nil.
func mapValue(m *yaml.Node, key string) *yaml.Node {
	if m == nil || m.Kind != yaml.MappingNode {
		return nil
	}
	for i := 0; i+1 < len(m.Content); i += 2 {
		if m.Content[i].Value == key {
			return m.Content[i+1]
		}
	}
	return nil
}

func sameNode(a, b *yaml.Node) bool {
	if a.Kind != b.Kind || a.Tag != b.Tag || a.Value != b.Value || len(a.Content) != len(b.Content) {
		return false
	}
	for i := range a.Content {
		if !sameNode(a.Content[i], b.Content[i]) {
			return false
		}
	}
	return true
}
