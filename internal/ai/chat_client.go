package ai

import (
	"net/http"
	"net/url"

	"github.com/lgldsilva/jackui/internal/config"
)

const chatProvider = "chat"

// NewChat returns the client the chat talks to: its own provider when one is
// set, else the title chain. A bad setting returns nil (chat off) instead of
// sending what the user types to another provider.
func NewChat(cfg config.ChatAIConfig, titles *Client) *Client {
	if !cfg.Set() {
		return titles
	}
	u, err := url.Parse(cfg.BaseURL)
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" || cfg.Model == "" {
		return nil
	}
	return &Client{
		breaker: newBreaker(),
		http: &http.Client{
			Timeout: InterpretTimeout,
			// A redirect would send the message somewhere the owner did not name.
			CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
		},
		slots: []Slot{{
			ID: chatProvider + ":" + cfg.Model, Provider: chatProvider, Model: cfg.Model,
			BaseURL: cfg.BaseURL, apiKey: cfg.APIKey,
			// Free gates what the title chain may spend on its own; naming the
			// chat's provider is already the operator's consent.
			Free: true,
		}},
	}
}
