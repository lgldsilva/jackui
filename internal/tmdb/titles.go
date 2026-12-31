package tmdb

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"slices"
	"strings"

	"github.com/lgldsilva/jackui/internal/httpretry"
)

// maxTitles bounds the candidates of one lookup: enough to tell namesakes apart.
const maxTitles = 5

// SetTransport replaces the HTTP transport; tests point the client at a fake TMDB.
func (c *Client) SetTransport(rt http.RoundTripper) { c.http.Transport = rt }

// Titles lists the catalog candidates for a title as typed, exact matches first
// and at most maxTitles. Nothing is cut from it (Match's release-name cleaning
// would turn "1917" into nothing and "Blade Runner 2049" into "Blade Runner").
// kind routes "tv" through SearchSeries, "movie" through /search/movie, and
// "" through /search/multi; year, above zero, narrows the search and only orders series.
func (c *Client) Titles(ctx context.Context, title string, year int, kind string) ([]Match, error) {
	if c == nil || c.apiKey == "" {
		return nil, ErrDisabled
	}
	key := titlesCacheKey(title, year, kind)
	if cached, ok := c.titlesCache.get(key); ok {
		return cached, nil
	}
	found, err := c.searchTitles(ctx, title, year, kind)
	if err != nil {
		return nil, err
	}
	rankTitles(found, title, year)
	found = found[:min(len(found), maxTitles)]
	c.titlesCache.set(key, found)
	return found, nil
}

func (c *Client) searchTitles(ctx context.Context, title string, year int, kind string) ([]Match, error) {
	switch kind {
	case "tv":
		return c.SearchSeries(ctx, title)
	case "movie":
		out, err := c.doSearch(ctx, "/search/movie", title, year)
		if err != nil {
			return nil, err
		}
		return candidatesOf(out, "movie", "movie"), nil
	default:
		out, err := c.doSearchMulti(ctx, title, year)
		if err != nil {
			return nil, err
		}
		return candidatesOf(out, kind, ""), nil
	}
}

// rankTitles puts the exact titles first and, among equals, the asked year,
// keeping TMDB's order otherwise. A year never drops a series: people also give
// the year of a season.
func rankTitles(found []Match, query string, year int) {
	want := strings.TrimSpace(query)
	score := func(m Match) int {
		points := 0
		if exactTitle(m, want) {
			points = 2
		}
		if year > 0 && m.Year == year {
			points++
		}
		return points
	}
	slices.SortStableFunc(found, func(a, b Match) int { return cmp.Compare(score(b), score(a)) })
}

func exactTitle(m Match, want string) bool {
	return strings.EqualFold(strings.TrimSpace(m.Title), want) ||
		(m.OriginalTitle != "" && strings.EqualFold(strings.TrimSpace(m.OriginalTitle), want))
}

// candidatesOf keeps the movie/tv entries of a search page (only kind, when
// set) in TMDB's order. forceKind sets media_type for endpoints that omit it.
func candidatesOf(out *multiSearchResp, kind, forceKind string) []Match {
	found := make([]Match, 0, len(out.Results))
	for _, r := range out.Results {
		if forceKind != "" {
			r.MediaType = forceKind
		}
		if (r.MediaType != "movie" && r.MediaType != "tv") || (kind != "" && r.MediaType != kind) {
			continue
		}
		found = append(found, catalogMatch(r))
	}
	return found
}

// catalogMatch converts one result; a missing poster leaves PosterURL empty,
// since the caller is looking for one title in particular.
func catalogMatch(r tmdbResult) Match {
	m := buildMatchFromResult(r)
	if r.PosterPath != "" {
		m.PosterURL = imageBase + r.PosterPath
	}
	return *m
}

// ImdbID is the IMDb id of a TMDB movie or show, "" when it has none. An
// upstream failure is an error: the caller must not read it as "no id".
func (c *Client) ImdbID(ctx context.Context, kind string, tmdbID int) (string, error) {
	if c == nil || c.apiKey == "" {
		return "", ErrDisabled
	}
	if kind != "movie" && kind != "tv" {
		return "", errors.New("tmdb: kind must be movie or tv")
	}
	u := fmt.Sprintf("%s/%s/%d/external_ids?api_key=%s", apiBase, kind, tmdbID, url.QueryEscape(c.apiKey))
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u, nil)
	if err != nil {
		return "", httpretry.RedactURL(err)
	}
	resp, err := httpretry.Do(ctx, c.http, req, httpretry.Policy{})
	if err != nil {
		return "", err
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode != http.StatusOK {
		return "", fmt.Errorf("tmdb external ids returned %d", resp.StatusCode)
	}
	var out struct {
		ImdbID string `json:"imdb_id"`
	}
	if err := decodeJSON(resp.Body, &out); err != nil {
		return "", err
	}
	return out.ImdbID, nil
}
