package config

import (
	"os"
	"strings"
)

// ChatAIConfig is an OpenAI-compatible provider of the chat's own, apart from the
// title-identification chain (which it may also precede, see Config.ChatAITitles).
type ChatAIConfig struct {
	BaseURL string
	Model   string
	APIKey  string
}

// Set reports whether any part was given, so that a half-written setting is
// seen as a mistake and not as "use the title chain".
func (c ChatAIConfig) Set() bool { return c != ChatAIConfig{} }

// trimURL drops the final slashes but keeps "/" itself, which NewChat refuses:
// emptied, a broken URL would read as "nothing set".
func trimURL(v string) string {
	v = strings.TrimSpace(v)
	if t := strings.TrimRight(v, "/"); t != "" {
		return t
	}
	return v
}

func applyChatEnv(cfg *Config) {
	if b, ok := envBool("JACKUI_CHAT_ENABLED"); ok {
		cfg.ChatEnabled = b
	}
	if b, ok := envBool("JACKUI_CHAT_AI_TITLES"); ok {
		cfg.ChatAITitles = b
	}
	cfg.ChatAI = ChatAIConfig{
		BaseURL: trimURL(os.Getenv("JACKUI_CHAT_AI_BASE_URL")),
		Model:   strings.TrimSpace(os.Getenv("JACKUI_CHAT_AI_MODEL")),
		APIKey:  strings.TrimSpace(os.Getenv("JACKUI_CHAT_AI_API_KEY")),
	} // Like a chain with credentials, it turns the AI on by being there: the chain
	// may be empty, and that is when it is needed most.
	if cfg.ChatAITitles && cfg.ChatAI.Set() && !aiTurnedOff() {
		cfg.AI.Enabled = true
	}
}
