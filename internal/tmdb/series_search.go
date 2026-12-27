package tmdb

import (
	"context"
	"net/url"
)

// SearchSeries lists the TV shows TMDB finds for a name, best first. A show
// without a poster stays (PosterURL is then empty): the caller is looking for
// one title in particular.
func (c *Client) SearchSeries(ctx context.Context, name string) ([]Match, error) {
	if c == nil || c.apiKey == "" {
		return nil, ErrDisabled
	}
	var out multiSearchResp
	if err := c.getJSON(ctx, "/search/tv", url.Values{"query": {name}, "include_adult": {"false"}}, &out); err != nil {
		return nil, err
	}
	found := make([]Match, 0, len(out.Results))
	for _, r := range out.Results {
		r.MediaType = "tv" // this endpoint omits it
		m := buildMatchFromResult(r)
		if r.PosterPath != "" {
			m.PosterURL = imageBase + r.PosterPath
		}
		found = append(found, *m)
	}
	return dedupeMatches(found), nil
}
