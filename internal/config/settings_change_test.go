package config

import (
	"path/filepath"
	"testing"
)

func TestUpdateAndSave_UndoesAFailedSave(t *testing.T) {
	cfg := &Config{Port: 1}
	set := func(port int) func(*Config) func(*Config) {
		return func(c *Config) func(*Config) {
			old := c.Port
			c.Port = port
			return func(c *Config) { c.Port = old }
		}
	}
	path := filepath.Join(t.TempDir(), "config.yaml")
	unlock := LockSettings()
	defer unlock()
	if err := cfg.UpdateAndSave(path, set(2)); err != nil || cfg.PortSnapshot() != 2 {
		t.Fatalf("err = %v, port = %d", err, cfg.PortSnapshot())
	}
	if err := cfg.UpdateAndSave(filepath.Join(path, "not-a-dir"), set(3)); err == nil || cfg.PortSnapshot() != 2 {
		t.Errorf("err = %v, port = %d, want an error and 2", err, cfg.PortSnapshot())
	}
	if onDisk, err := Load(path); err != nil || onDisk.Port != 2 {
		t.Errorf("on disk: %+v (%v)", onDisk, err)
	}
}

func TestEnvManaged(t *testing.T) {
	const name = "JACKUI_TEST_MANAGED"
	cases := []struct {
		value                      string
		integer, text, flag, exact bool
	}{
		{"", false, false, false, false},
		{"0", true, true, false, false},
		{"1", true, true, true, true},
		{"-1", false, true, false, false},
		{"true", false, true, true, true},
		{"TRUE", false, true, true, false},
	}
	for _, c := range cases {
		t.Setenv(name, c.value)
		if EnvIntManaged(name) != c.integer || EnvTextManaged(name) != c.text ||
			EnvFlagManaged(name) != c.flag || EnvHLSRenditionsManaged(name) != c.exact {
			t.Errorf("%q: int=%v text=%v flag=%v exact=%v", c.value, EnvIntManaged(name), EnvTextManaged(name),
				EnvFlagManaged(name), EnvHLSRenditionsManaged(name))
		}
	}
}
