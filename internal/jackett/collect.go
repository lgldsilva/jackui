package jackett

import (
	"context"
	"errors"
	"fmt"
	"time"
)

// searchAllLimits keeps a search over every source short enough to wait for.
var searchAllLimits = Limits{Each: 15 * time.Second, Total: 40 * time.Second}

// errNoList says the sources to ask are not known, not that they failed.
var errNoList = errors.New("no indexer to ask")

// Limits bounds a Collect: Each for one indexer, Total for all of them.
type Limits struct{ Each, Total time.Duration }

// Collect gathers what the indexers find within the limits. Jackett's own "all"
// search answers only after its slowest indexer, which can take many minutes
// and loses every result to the caller's timeout. It fails only if no indexer
// answered.
func (c *Client) Collect(ctx context.Context, query, category string, indexers []string, limits Limits) ([]Result, error) {
	limited, cancel := context.WithTimeout(ctx, limits.Total)
	defer cancel()
	found := []Result{}
	answered := false
	var failures []error
	err := c.StreamSearch(limited, query, category, indexers, limits.Each, func(hit IndexerHit) {
		if hit.Err != nil {
			failures = append(failures, hit.Err)
			return
		}
		answered = true
		found = append(found, hit.Results...)
	})
	if err != nil {
		return nil, fmt.Errorf("%w: %w", errNoList, err)
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if !answered && len(failures) == 0 {
		return nil, errNoList
	}
	if !answered {
		return nil, fmt.Errorf("no indexer answered: %w", errors.Join(failures...))
	}
	return found, nil
}
