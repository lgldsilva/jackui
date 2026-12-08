package config

import (
	"encoding/base64"
	"strings"
	"testing"
)

func validPublication(t *testing.T) PublicationConfig {
	t.Helper()
	return PublicationConfig{Enabled: true, NodeID: "primary-1", DriveClientID: "id", DriveClientSecret: "secret",
		DriveRefreshToken: "refresh", StateKey: base64.StdEncoding.EncodeToString(make([]byte, 32)), CacheDir: t.TempDir()}
}

func TestPublicationIsOffByDefaultAndReadsTheEnv(t *testing.T) {
	cfg := &Config{}
	applyPublicationEnv(cfg)
	if cfg.Publication.Enabled {
		t.Fatal("publication on without JACKUI_PUBLICATION_ENABLED")
	}
	t.Setenv("JACKUI_PUBLICATION_ENABLED", "true")
	t.Setenv("JACKUI_PUBLICATION_NODE_ID", " primary-1 ")
	t.Setenv("JACKUI_PUBLICATION_DRIVE_CLIENT_ID", "cid")
	t.Setenv("JACKUI_PUBLICATION_DRIVE_CLIENT_SECRET", "csecret")
	t.Setenv("JACKUI_PUBLICATION_DRIVE_REFRESH_TOKEN", "rtoken")
	t.Setenv("JACKUI_PUBLICATION_STATE_KEY", "a2V5")
	t.Setenv("JACKUI_PUBLICATION_CACHE_DIR", "/data/publication")
	applyPublicationEnv(cfg)
	p := cfg.Publication
	if !p.Enabled || p.NodeID != "primary-1" || p.DriveClientID != "cid" || p.DriveClientSecret != "csecret" ||
		p.DriveRefreshToken != "rtoken" || p.StateKey != "a2V5" || p.CacheDir != "/data/publication" {
		t.Fatalf("publication=%+v", p)
	}
}

func TestPublicationValidate(t *testing.T) {
	if err := (PublicationConfig{}).Validate(NodeConfig{}, false); err != nil {
		t.Fatalf("disabled must always validate: %v", err)
	}
	if err := validPublication(t).Validate(NodeConfig{}, true); err != nil {
		t.Fatalf("valid: %v", err)
	}
	if key, err := validPublication(t).Key(); err != nil || len(key) != 32 {
		t.Fatalf("key=%d err=%v", len(key), err)
	}
	for name, tc := range map[string]struct {
		mut  func(*PublicationConfig)
		node NodeConfig
		auth bool
	}{
		"auth off":       {func(*PublicationConfig) {}, NodeConfig{}, false},
		"bad node id":    {func(p *PublicationConfig) { p.NodeID = "Primary 1" }, NodeConfig{}, true},
		"no client id":   {func(p *PublicationConfig) { p.DriveClientID = "" }, NodeConfig{}, true},
		"no secret":      {func(p *PublicationConfig) { p.DriveClientSecret = " " }, NodeConfig{}, true},
		"no refresh":     {func(p *PublicationConfig) { p.DriveRefreshToken = "" }, NodeConfig{}, true},
		"short key":      {func(p *PublicationConfig) { p.StateKey = base64.StdEncoding.EncodeToString(make([]byte, 16)) }, NodeConfig{}, true},
		"not base64":     {func(p *PublicationConfig) { p.StateKey = "!!" }, NodeConfig{}, true},
		"relative cache": {func(p *PublicationConfig) { p.CacheDir = "cache" }, NodeConfig{}, true},
		"no cache":       {func(p *PublicationConfig) { p.CacheDir = "" }, NodeConfig{}, true},
		"swarm port":     {func(p *PublicationConfig) { p.SwarmPort = 70000 }, NodeConfig{}, true},
		"tiny cache":     {func(p *PublicationConfig) { p.CacheMB = 8 }, NodeConfig{}, true},
	} {
		p := validPublication(t)
		tc.mut(&p)
		err := p.Validate(tc.node, tc.auth)
		if err == nil {
			t.Fatalf("%s: accepted", name)
		}
		for _, secret := range []string{"secret", "refresh"} {
			if strings.Contains(err.Error(), secret) && name != "no secret" && name != "no refresh" {
				t.Fatalf("%s: the error leaks a secret: %v", name, err)
			}
		}
	}
}

// Load refuses to boot with the pipeline enabled but unsafe.
func TestLoadRefusesAnUnsafePublicationConfig(t *testing.T) {
	t.Setenv("JACKUI_AUTH_ENABLED", "0")
	t.Setenv("JACKUI_PUBLICATION_ENABLED", "1")
	if _, err := Load(t.TempDir() + "/config.yaml"); err == nil || !strings.Contains(err.Error(), "JACKUI_PUBLICATION_ENABLED requires auth") {
		t.Fatalf("err=%v, want the auth refusal", err)
	}
}

// An edge node publishes too (its own node id, its own swarm); private
// torrents are refused there unless the operator says otherwise, since
// their trackers carry the primary's passkey.
func TestPublicationOnAnEdgeNode(t *testing.T) {
	edge := NodeConfig{Role: NodeRoleEdge, PrimaryURL: "https://p"}
	p := validPublication(t)
	if err := p.Validate(edge, true); err != nil {
		t.Fatalf("edge: %v", err)
	}
	if !p.RefusesPrivate(edge) || p.RefusesPrivate(NodeConfig{}) {
		t.Fatal("private torrents: want refused on the edge and allowed on the primary by default")
	}
	no, yes := false, true
	p.RefusePrivate = &no
	if p.RefusesPrivate(edge) {
		t.Fatal("an explicit JACKUI_PUBLICATION_REFUSE_PRIVATE=false is ignored on the edge")
	}
	p.RefusePrivate = &yes
	if !p.RefusesPrivate(NodeConfig{}) {
		t.Fatal("an explicit JACKUI_PUBLICATION_REFUSE_PRIVATE=true is ignored on the primary")
	}
}

func TestPublicationSwarmSettingsFromEnv(t *testing.T) {
	cfg := &Config{}
	applyPublicationEnv(cfg)
	if !cfg.Publication.DirectEnabled() || cfg.Publication.CacheBytes() != defaultPublicationCacheMB<<20 || cfg.Publication.SwarmPort != 0 {
		t.Fatalf("defaults=%+v", cfg.Publication)
	}
	t.Setenv("JACKUI_PUBLICATION_SWARM_PORT", "42070")
	t.Setenv("JACKUI_PUBLICATION_CACHE_MB", "1024")
	t.Setenv("JACKUI_PUBLICATION_REFUSE_PRIVATE", "true")
	t.Setenv("JACKUI_PUBLICATION_DIRECT", "false")
	applyPublicationEnv(cfg)
	p := cfg.Publication
	if p.SwarmPort != 42070 || p.CacheBytes() != 1024<<20 || p.RefusePrivate == nil || !*p.RefusePrivate || p.DirectEnabled() {
		t.Fatalf("publication=%+v", p)
	}
}
