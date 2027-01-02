package ai

import (
	"context"
	"errors"
	"time"

	"github.com/lgldsilva/jackui/internal/config"
)

// ownTitleTimeout leaves the chain some of the caller's time when the operator's
// provider hangs (resolving art allows about 25s in all).
var ownTitleTimeout = 12 * time.Second

// fairTitleTime is what a model must have had before running out of the caller's
// time counts against it: the ones before it may have used most of that.
var fairTitleTime = 5 * time.Second

// ownTitleRPM spaces the calls: a page of new cards asks for all its titles at
// once, and the chat spends the same quota.
const ownTitleRPM = 60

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
	// backed: the chain has a model to ask if this one does not answer.
	backed bool
}

func (c *Client) titleTurns() []titleTurn {
	if c == nil {
		return nil
	}
	var chain, out []titleTurn
	backed := false
	for _, s := range c.slotList() {
		t := titleTurn{client: c, slot: s}
		chain = append(chain, t)
		backed = backed || t.available()
	}
	for _, s := range c.own.slotList() {
		out = append(out, titleTurn{client: c.own, slot: s, own: true, backed: backed})
	}
	return append(out, chain...)
}

func (t titleTurn) available() bool {
	return t.client.breaker.available(t.slot.Provider, t.slot.ID)
}

var errParked = errors.New("ai: provider set aside while waiting for a turn")

// ask sends one request and keeps the breaker up to date. read, when given, takes
// the reply; its error counts as a failure of the model. Only a model that was
// really asked, and had time to answer, is blamed.
func (t titleTurn) ask(ctx context.Context, system, user string, jsonMode bool, read func(string) error) (string, error) {
	if err := ctx.Err(); err != nil {
		return "", err
	}
	// Its wait and its answer leave the chain enough of the caller's time.
	if deadline, ok := ctx.Deadline(); ok && t.backed {
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(ctx, time.Until(deadline)*3/5)
		defer cancel()
	}
	if err := t.client.limiter.reserve(ctx, t.slot.Provider); err != nil {
		return "", err
	}
	if !t.available() {
		return "", errParked // by a request that was ahead of this one
	}
	asked := ctx
	if t.own {
		var cancel context.CancelFunc
		asked, cancel = context.WithTimeout(ctx, ownTitleTimeout)
		defer cancel()
	}
	began := time.Now()
	content, _, _, err := t.client.chatPaced(asked, t.slot, system, user, jsonMode, false)
	if err == nil && read != nil {
		err = read(content)
	}
	if err == nil {
		t.client.breaker.recordSuccess(t.slot.Provider, t.slot.ID)
		return content, nil
	}
	gaveUp := ctx.Err()
	switch {
	case errors.Is(gaveUp, context.Canceled), gaveUp != nil && time.Since(began) < fairTitleTime:
	case t.own && errors.Is(err, errModelNotFound): // no other model to look for
		t.client.breaker.recordFailure(t.slot.ID)
	default:
		t.client.noteChainFailure(t.slot, err)
	}
	return "", err
}
