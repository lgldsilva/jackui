package jackett

import (
	"context"
	"errors"
	"fmt"
	"time"
)

// Limits bounds a Collect: Each for one indexer, Total for all of them.
type Limits struct{ Each, Total time.Duration }

func asksAll(indexers []string) bool {
	return len(indexers) == 0 || indexers[0] == "all" || indexers[0] == ""
}

// withoutQuiet drops the indexers that recently kept running out of time.
func (c *Client) withoutQuiet(all []Indexer) []Indexer {
	kept := make([]Indexer, 0, len(all))
	for _, idx := range all {
		if !c.quiet.skip(idx.ID) {
			kept = append(kept, idx)
		}
	}
	if len(kept) == 0 {
		return all
	}
	return kept
}

// Collect gathers what the indexers find within the limits. Jackett's own "all"
// search answers only after its slowest indexer, which can take many minutes
// and loses every result to the caller's timeout. It fails only if no indexer
// answered. When asked for all of them it skips, for a while, those that keep
// running out of time.
func (c *Client) Collect(ctx context.Context, query, category string, indexers []string, limits Limits) ([]Result, error) {
	limited, cancel := context.WithTimeout(ctx, limits.Total)
	defer cancel()
	found := []Result{}
	if limits.Each == 0 {
		limits.Each = defaultIndexerTimeout
	}
	gen := c.quiet.generation()
	targets, err := c.searchTargets(limited, indexers)
	if err != nil {
		return nil, err
	}
	if asksAll(indexers) {
		targets = c.withoutQuiet(targets)
	}
	started := time.Now()
	answered, replies := false, 0
	silent := map[string]time.Time{}
	var failures []error
	c.searchEach(limited, query, category, targets, limits.Each, func(hit IndexerHit) {
		switch {
		case hit.Err != nil && hit.Duration >= limits.Each:
			silent[hit.IndexerID] = time.Now()
		case hit.Err == nil || limited.Err() == nil:
			replies++
			c.quiet.answered(gen, hit.IndexerID)
		}
		if hit.Err != nil {
			failures = append(failures, hit.Err)
			return
		}
		answered = true
		found = append(found, hit.Results...)
	})
	// With most of them silent the trouble is Jackett or the network.
	if answered && len(silent) <= replies {
		c.quiet.blame(gen, started, silent)
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if !answered && len(failures) == 0 {
		return nil, errors.New("no indexer to ask")
	}
	if !answered {
		return nil, fmt.Errorf("no indexer answered: %w", errors.Join(failures...))
	}
	return found, nil
}
