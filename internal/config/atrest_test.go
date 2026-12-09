package config

import (
	"encoding/base64"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func writeConfig(t *testing.T, body string) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "config.yaml")
	if err := os.WriteFile(path, []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
	return path
}

func encryptedConfig() string {
	return "port: 8989\nexternal:\n  mounts:\n    - name: Media\n      path: /m\n      encrypt: true\n"
}

func TestLoadFailsClosedWithoutMasterKey(t *testing.T) {
	path := writeConfig(t, encryptedConfig())
	t.Setenv("JACKUI_ATREST_MASTER_KEY", "")
	if _, err := Load(path); err == nil {
		t.Fatal("boot with an encrypted mount and no master key succeeded")
	}
	t.Setenv("JACKUI_ATREST_MASTER_KEY", validMasterKey())
	cfg, err := Load(path)
	if err != nil {
		t.Fatalf("Load with a valid key: %v", err)
	}
	if got := cfg.EncryptedMountNames(); len(got) != 1 || got[0] != "Media" {
		t.Fatalf("encrypted mounts = %v", got)
	}
}

func TestSaveRefusesDisablingEncryption(t *testing.T) {
	path := writeConfig(t, encryptedConfig())
	t.Setenv("JACKUI_ATREST_MASTER_KEY", validMasterKey())
	cfg, err := Load(path)
	if err != nil {
		t.Fatal(err)
	}
	cfg.External.Mounts[0].Encrypt = false
	if err := cfg.Save(path); err == nil {
		t.Fatal("saving with encryption disabled on a previously encrypted mount succeeded")
	}
	// Keeping it on saves normally.
	cfg.External.Mounts[0].Encrypt = true
	if err := cfg.Save(path); err != nil {
		t.Fatalf("Save with encryption kept: %v", err)
	}
	// A rename that keeps encryption on is not a disable.
	cfg.External.Mounts[0].Name = "Media Renamed"
	if err := cfg.Save(path); err != nil {
		t.Fatalf("rename with encryption kept: %v", err)
	}
	// A new plaintext mount over the encrypted path is refused by path.
	if _, err := Load(path); err != nil {
		t.Fatal(err)
	}
	cfg.External.Mounts = []ExternalMount{{Name: "Fresh", Path: "/m"}}
	if err := cfg.Save(path); !errors.Is(err, ErrEncryptionDisable) {
		t.Fatalf("plaintext mount over encrypted path: %v", err)
	}
	// Removing the encrypted mount is refused too: otherwise a second save could
	// re-add the path as plaintext.
	if _, err := Load(path); err != nil {
		t.Fatal(err)
	}
	cfg.External.Mounts = nil
	if err := cfg.Save(path); !errors.Is(err, ErrEncryptionDisable) {
		t.Fatalf("removal of an encrypted mount: %v", err)
	}
}

func validMasterKey() string { return base64.StdEncoding.EncodeToString(make([]byte, 32)) }

func TestAtRestMasterKeyValidation(t *testing.T) {
	cases := []struct {
		name string
		key  string
		ok   bool
	}{
		{"valid", validMasterKey(), true},
		{"empty", "", false},
		{"not base64", "!!!!", false},
		{"short", base64.StdEncoding.EncodeToString([]byte("short")), false},
		{"long", base64.StdEncoding.EncodeToString(make([]byte, 33)), false},
		{"padded spaces", " " + validMasterKey() + " ", true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			_, err := (AtRestConfig{MasterKey: tc.key}).Key()
			if tc.ok && err != nil {
				t.Fatalf("Key() = %v, want nil", err)
			}
			if !tc.ok && err == nil {
				t.Fatal("Key() = nil, want error")
			}
		})
	}
}

func TestAtRestConfigured(t *testing.T) {
	if (AtRestConfig{}).Configured() {
		t.Fatal("empty key reported configured")
	}
	if !(AtRestConfig{MasterKey: "  " + validMasterKey() + "\n"}).Configured() {
		t.Fatal("spaced key reported unconfigured")
	}
}

func TestAtRestValidateFailsClosed(t *testing.T) {
	// No encrypted mount: the key is not required, even for future mounts.
	if err := (AtRestConfig{}).Validate(nil); err != nil {
		t.Fatalf("no encrypted mounts must validate: %v", err)
	}
	if err := (AtRestConfig{}).Validate([]string{"Media"}); err == nil {
		t.Fatal("encrypted mount without master key must fail")
	}
	if err := (AtRestConfig{MasterKey: "bad"}).Validate([]string{"Media"}); err == nil {
		t.Fatal("invalid master key must fail")
	}
	if err := (AtRestConfig{MasterKey: validMasterKey()}).Validate([]string{"Media"}); err != nil {
		t.Fatalf("valid key must validate: %v", err)
	}
}

func TestEncryptedMountNames(t *testing.T) {
	cfg := &Config{External: ExternalConfig{Mounts: []ExternalMount{
		{Name: "Plain", Path: "/p"},
		{Name: "Media", Path: "/m", Encrypt: true},
		{Name: "Archive", Path: "/a", Encrypt: true},
	}}}
	got := cfg.EncryptedMountNames()
	if len(got) != 2 || got[0] != "Media" || got[1] != "Archive" {
		t.Fatalf("EncryptedMountNames() = %v", got)
	}
}

func TestApplyEncryptedMountsEnv(t *testing.T) {
	t.Setenv("JACKUI_ENCRYPTED_MOUNTS", "media, Archive ,missing,")
	cfg := &Config{External: ExternalConfig{Mounts: []ExternalMount{
		{Name: "Media", Path: "/m"},
		{Name: "Archive", Path: "/a"},
		{Name: "Other", Path: "/o"},
	}}}
	applyEncryptedMountsEnv(cfg)
	if !cfg.External.Mounts[0].Encrypt || !cfg.External.Mounts[1].Encrypt {
		t.Fatalf("named mounts not encrypted: %+v", cfg.External.Mounts)
	}
	if cfg.External.Mounts[2].Encrypt {
		t.Fatal("unnamed mount was encrypted")
	}
	ws := takeEnvWarnings()
	if len(ws) != 1 || ws[0].Name != "JACKUI_ENCRYPTED_MOUNTS" || ws[0].Value != "missing" {
		t.Fatalf("warnings = %+v, want one for the unknown mount", ws)
	}
	if strings.Contains(ws[0].Reason, "master") {
		t.Fatal("warning reason must be about the mount name")
	}
}

func TestApplyAtRestEnv(t *testing.T) {
	t.Setenv("JACKUI_ATREST_MASTER_KEY", "  "+validMasterKey()+"\n")
	cfg := &Config{}
	applyAtRestEnv(cfg)
	if cfg.AtRest.MasterKey != validMasterKey() {
		t.Fatalf("master key = %q, want trimmed value", cfg.AtRest.MasterKey)
	}
}
