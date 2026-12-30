package config

import "testing"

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
