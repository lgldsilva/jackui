package tmdb

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/lgldsilva/jackui/internal/httpretry"
)

// maxTitles bounds the candidates of one lookup: enough to tell namesakes apart.
const maxTitles = 5

// SetTransport replaces the HTTP transport; tests point the client at a fake TMDB.
func (c *Client) SetTransport(rt http.RoundTripper) { c.http.Transport = rt }

var errUnfinishedSearch = errors.New("tmdb: search ended before any candidate")

// Titles lists the catalog candidates for a title as typed, exact matches first
// and at most maxTitles. Nothing is cut from it (Match's release-name cleaning
// would turn "1917" into nothing and "Blade Runner 2049" into "Blade Runner").
// kind routes "tv" through /search/tv, "movie" through /search/movie, and
// "" through /search/multi; year, above zero, narrows the search and only orders series.
func (c *Client) Titles(ctx context.Context, title string, year int, kind string) ([]Match, error) {
	if c == nil || c.apiKey == "" {
		return nil, ErrDisabled
	}
	key := titlesCacheKey(title, year, kind)
	if cached, ok := c.titlesCache.get(key); ok {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		return cached, nil
	}
	found, complete, err := c.searchTitles(ctx, title, year, kind)
	if err != nil {
		return nil, err
	}
	rankTitles(found, title, year)
	found = found[:min(len(found), maxTitles)]
	if complete {
		err = c.titlesCache.set(ctx, key, found)
	} else if err = ctx.Err(); err == nil && len(found) == 0 {
		err = errUnfinishedSearch
	}
	if err != nil {
		return nil, err
	}
	return found, nil
}

func (c *Client) searchTitles(ctx context.Context, title string, year int, kind string) ([]Match, bool, error) {
	path, queryYear := "/search/multi", year
	switch kind {
	case "tv":
		path, queryYear = "/search/tv", 0
	case "movie":
		path = "/search/movie"
	}
	enough := func(found []Match) bool { return enoughExactTitles(found, title, year) }
	return searchPages(kind, enough, func(page int) (*multiSearchResp, error) {
		q := searchQuery(title, queryYear)
		if page > 1 || kind == "tv" {
			q.Set("page", strconv.Itoa(page))
		}
		if page > 1 {
			return c.extraTitlePage(ctx, path, q)
		}
		return c.doSearch(ctx, path, q)
	})
}

func (c *Client) extraTitlePage(ctx context.Context, path string, q url.Values) (*multiSearchResp, error) {
	// Optional pages and their retries must leave time to return earlier matches.
	const reserve = 250 * time.Millisecond
	budget := time.Second
	if deadline, ok := ctx.Deadline(); ok {
		budget = min(budget, time.Until(deadline)-reserve)
	}
	if budget <= 0 {
		return nil, context.DeadlineExceeded
	}
	ctx, cancel := context.WithTimeout(ctx, budget)
	defer cancel()
	return c.doSearch(ctx, path, q)
}

func enoughExactTitles(found []Match, title string, year int) bool {
	want := strings.TrimSpace(title)
	count := 0
	for _, m := range found {
		if exactTitle(m, want) && (year <= 0 || m.Year == year) {
			count++
		}
	}
	return count >= maxTitles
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

// Single-kind endpoints omit media_type. Mixed pages can also contain people.
func candidatesOf(out *multiSearchResp, kind string) []Match {
	found := make([]Match, 0, len(out.Results))
	for _, r := range out.Results {
		if kind != "" {
			r.MediaType = kind
		}
		if r.MediaType != "movie" && r.MediaType != "tv" {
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
