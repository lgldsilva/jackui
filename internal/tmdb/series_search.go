package tmdb

import (
	"context"
	"strconv"
)

// maxSeriesPages also bounds movie and mixed catalog lookups.
const maxSeriesPages = 3

// SearchSeries lists the TV shows TMDB finds for a name, best first. A show
// without a poster stays (PosterURL is then empty): the caller is looking for
// one title in particular.
func (c *Client) SearchSeries(ctx context.Context, name string) ([]Match, error) {
	if c == nil || c.apiKey == "" {
		return nil, ErrDisabled
	}
	found, _, err := searchPages(name, "tv", func(page int) (*multiSearchResp, error) {
		q := searchQuery(name, 0)
		q.Set("page", strconv.Itoa(page))
		var out multiSearchResp
		err := c.getJSON(ctx, "/search/tv", q, &out)
		return &out, err
	})
	return found, err
}

// searchPages keeps useful results after a later failure. Only a search that
// reached its stopping condition can be cached. TV always scans the bounded
// set because even a later namesake may match the requested year.
func searchPages(title, kind string, fetch func(int) (*multiSearchResp, error)) (found []Match, complete bool, err error) {
	for page := 1; page <= maxSeriesPages; page++ {
		out, err := fetch(page)
		if err != nil {
			if page == 1 {
				return nil, false, err
			}
			return found, false, nil
		}
		found = dedupeMatches(append(found, candidatesOf(out, kind)...))
		if page >= out.TotalPages || (kind != "tv" && enoughExactTitles(found, title)) {
			break
		}
	}
	return found, true, nil
}
