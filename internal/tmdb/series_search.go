package tmdb

import (
	"context"
	"net/url"
	"strconv"
)

// maxSeriesPages bounds a search, 20 shows a page: enough to reach the lesser
// known of many namesakes.
const maxSeriesPages = 3

// SearchSeries lists the TV shows TMDB finds for a name, best first. A show
// without a poster stays (PosterURL is then empty): the caller is looking for
// one title in particular.
func (c *Client) SearchSeries(ctx context.Context, name string) ([]Match, error) {
	if c == nil || c.apiKey == "" {
		return nil, ErrDisabled
	}
	found := []Match{}
	for page, last := 1, 1; page <= min(last, maxSeriesPages); page++ {
		var out struct {
			multiSearchResp
			TotalPages int `json:"total_pages"`
		}
		q := url.Values{"query": {name}, "include_adult": {"false"}, "page": {strconv.Itoa(page)}}
		if err := c.getJSON(ctx, "/search/tv", q, &out); err != nil {
			if page > 1 {
				break // what was found is worth more than the rest
			}
			return nil, err
		}
		last = out.TotalPages
		found = append(found, seriesOf(out.multiSearchResp)...)
	}
	return dedupeMatches(found), nil
}

func seriesOf(out multiSearchResp) []Match {
	found := make([]Match, 0, len(out.Results))
	for _, r := range out.Results {
		r.MediaType = "tv" // this endpoint omits it
		m := buildMatchFromResult(r)
		if r.PosterPath != "" {
			m.PosterURL = imageBase + r.PosterPath
		}
		found = append(found, *m)
	}
	return found
}
