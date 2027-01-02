package ai

import (
	"context"
	"time"

	"github.com/lgldsilva/jackui/internal/config"
)

const (
	// ownTitleTimeout leaves the chain some of the caller's time when the
	// operator's provider hangs (resolving art allows about 25s in all).
	ownTitleTimeout = 12 * time.Second
	// ownTitleRPM spaces the calls: a page of new cards asks for all its titles
	// at once, and the chat spends the same quota.
	ownTitleRPM = 30
)

// NewTitles is New with the operator's own provider, the one the chat uses, asked
// before the chain. It stays out of the chain itself, which the benchmark ranks,
// replaces and fills with what it discovers.
func NewTitles(cfg config.AIConfig, own config.ChatAIConfig) *Client {
	if !cfg.Enabled {
		return nil
	}
	c := newClient(cfg)
	if own.Set() {
		if c.own = NewChat(own, nil); c.own != nil {
			c.own.limiter = newProviderLimiter(map[string]int{chatProvider: ownTitleRPM})
		}
	}
	if c.own == nil && len(c.slots) == 0 {
		return nil
	}
	return c
}

// TitleSlots is what a title is asked of, in order.
func (c *Client) TitleSlots() []Slot {
	var out []Slot
	for _, t := range c.titleTurns() {
		out = append(out, t.slot)
	}
	return out
}

// titleTurn is one provider to ask, with the client that keeps its state.
type titleTurn struct {
	client *Client
	slot   Slot
	own    bool
}

func (c *Client) titleTurns() []titleTurn {
	if c == nil {
		return nil
	}
	var out []titleTurn
	for _, s := range c.own.slotList() {
		out = append(out, titleTurn{client: c.own, slot: s, own: true})
	}
	for _, s := range c.slotList() {
		out = append(out, titleTurn{client: c, slot: s})
	}
	return out
}

func (t titleTurn) available() bool {
	return t.client.breaker.available(t.slot.Provider, t.slot.ID)
}

// ask sends one request and keeps the breaker up to date. read, when given, takes
// the reply; its error counts as a failure of the model.
func (t titleTurn) ask(ctx context.Context, system, user string, jsonMode bool, read func(string) error) (string, error) {
	asked := ctx
	if t.own {
		var cancel context.CancelFunc
		asked, cancel = context.WithTimeout(ctx, ownTitleTimeout)
		defer cancel()
	}
	content, _, _, err := t.client.chat(asked, t.slot, system, user, jsonMode)
	if err == nil && read != nil {
		err = read(content)
	}
	if err == nil {
		t.client.breaker.recordSuccess(t.slot.Provider, t.slot.ID)
		return content, nil
	}
	// Waiting for its turn until the caller gave up says nothing about the provider.
	if !t.own || ctx.Err() == nil {
		t.client.noteChainFailure(t.slot, err)
	}
	return "", err
}
