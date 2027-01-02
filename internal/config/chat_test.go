package config

import (
	"gopkg.in/yaml.v3"
	"os"
	"slices"
	"testing"
)

func TestApplyChatEnv(t *testing.T) {
	cfg := &Config{}
	applyChatEnv(cfg)
	if cfg.ChatEnabled {
		t.Fatal("chat should default to off")
	}

	t.Setenv("JACKUI_CHAT_ENABLED", "1")
	applyChatEnv(cfg)
	if !cfg.ChatEnabled {
		t.Fatal("JACKUI_CHAT_ENABLED=1 should enable chat")
	}

	t.Setenv("JACKUI_CHAT_ENABLED", "0")
	applyChatEnv(cfg)
	if cfg.ChatEnabled {
		t.Fatal("JACKUI_CHAT_ENABLED=0 should disable chat")
	}

	t.Setenv("JACKUI_CHAT_ENABLED", "not-a-bool")
	cfg.ChatEnabled = false
	applyChatEnv(cfg)
	if cfg.ChatEnabled {
		t.Fatal("invalid JACKUI_CHAT_ENABLED should leave chat disabled")
	}
}

func TestApplyChatEnvOwnProvider(t *testing.T) {
	for _, k := range []string{"BASE_URL", "MODEL", "API_KEY"} {
		t.Setenv("JACKUI_CHAT_AI_"+k, "")
	}
	cfg := &Config{}
	applyChatEnv(cfg)
	if cfg.ChatAI.Set() {
		t.Fatal("no own provider by default")
	}
	t.Setenv("JACKUI_CHAT_AI_BASE_URL", " http://bridge:32125/v1/ ")
	t.Setenv("JACKUI_CHAT_AI_MODEL", " glm-5.3-flash ")
	t.Setenv("JACKUI_CHAT_AI_API_KEY", " k ")
	applyChatEnv(cfg)
	if want := (ChatAIConfig{BaseURL: "http://bridge:32125/v1", Model: "glm-5.3-flash", APIKey: "k"}); cfg.ChatAI != want {
		t.Fatalf("got %+v, want %+v", cfg.ChatAI, want)
	}
	if !cfg.ChatAI.Set() || !maskedEnvKeys["JACKUI_CHAT_AI_API_KEY"] {
		t.Fatal("the provider must be set and its key masked")
	}
	if got := ActiveEnvOverrides()["JACKUI_CHAT_AI_API_KEY"]; got == "" || got == "k" {
		t.Fatalf("key must be reported masked, got %q", got)
	}
}

func TestApplyChatEnvKeepsABrokenURLVisible(t *testing.T) {
	t.Setenv("JACKUI_CHAT_AI_BASE_URL", "/")
	cfg := &Config{}
	applyChatEnv(cfg)
	if !cfg.ChatAI.Set() {
		t.Fatal("a broken URL must not read as \"nothing set\"")
	}
}

func TestApplyChatEnvTitlesOnlyWhenAsked(t *testing.T) {
	for value, want := range map[string]bool{"": false, "0": false, "1": true} {
		t.Setenv("JACKUI_CHAT_AI_TITLES", value)
		cfg := &Config{}
		applyChatEnv(cfg)
		if cfg.ChatAITitles != want {
			t.Errorf("%q: got %v", value, cfg.ChatAITitles)
		}
	}
}

// The chain may be empty, and the provider still has to be asked.
func TestApplyEnvOwnTitleProviderNeedsNoChain(t *testing.T) {
	for _, k := range []string{"GROQ_API_KEY", "OPENROUTER_API_KEY", "OPENCODE_API_KEY", "GEMINI_API_KEY", "OLLAMA_BASE_URL"} {
		t.Setenv(k, "")
	}
	t.Setenv("JACKUI_CHAT_AI_BASE_URL", "http://bridge:32125/v1")
	t.Setenv("JACKUI_CHAT_AI_MODEL", "m")
	for _, tc := range []struct {
		titles, ai string
		want       bool
	}{{"1", "", true}, {"", "", false}, {"1", "0", false}, {"1", "false", false}} {
		t.Setenv("JACKUI_CHAT_AI_TITLES", tc.titles)
		t.Setenv("JACKUI_AI_ENABLED", tc.ai)
		cfg := &Config{}
		applyEnvOverrides(cfg)
		if cfg.AI.Enabled != tc.want {
			t.Errorf("%+v: enabled = %v", tc, cfg.AI.Enabled)
		}
	}
}

// What turns the AI off has to reach the container along with what turns it on.
func TestComposePassesTheSwitchesOfTheAI(t *testing.T) {
	raw, err := os.ReadFile("../../docker-compose.yml")
	if err != nil {
		t.Fatal(err)
	}
	var compose struct {
		Services map[string]struct {
			Environment []string `yaml:"environment"`
		} `yaml:"services"`
	}
	if err := yaml.Unmarshal(raw, &compose); err != nil {
		t.Fatal(err)
	}
	env := compose.Services["jackui"].Environment
	for _, want := range []string{
		"JACKUI_AI_ENABLED=${JACKUI_AI_ENABLED:-}", "JACKUI_CHAT_AI_TITLES=${JACKUI_CHAT_AI_TITLES:-false}",
		"JACKUI_CHAT_AI_BASE_URL=${JACKUI_CHAT_AI_BASE_URL:-}", "JACKUI_CHAT_AI_MODEL=${JACKUI_CHAT_AI_MODEL:-}", "JACKUI_CHAT_AI_API_KEY=${JACKUI_CHAT_AI_API_KEY:-}",
	} {
		if !slices.Contains(env, want) {
			t.Errorf("%s is not passed on", want)
		}
	}
}
