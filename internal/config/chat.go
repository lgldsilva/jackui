package config

func applyChatEnv(cfg *Config) {
	if b, ok := envBool("JACKUI_CHAT_ENABLED"); ok {
		cfg.ChatEnabled = b
	}
}
