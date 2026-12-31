package tmdb

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/url"

	"github.com/lgldsilva/jackui/internal/httpretry"
)

// maxTitles bounds the candidates of one lookup: enough to tell namesakes apart.
const maxTitles = 5

// SetTransport replaces the HTTP transport; tests point the client at a fake TMDB.
func (c *Client) SetTransport(rt http.RoundTripper) { c.http.Transport = rt }

// Titles lists the catalog candidates for a title as typed, best first and at
// most maxTitles. Nothing is cut from it (Match's release-name cleaning would
// turn "1917" into nothing and "Blade Runner 2049" into "Blade Runner"). kind
// keeps only "movie" or "tv" results; year, above zero, narrows the search.
func (c *Client) Titles(ctx context.Context, title string, year int, kind string) ([]Match, error) {
	if c == nil || c.apiKey == "" {
		return nil, ErrDisabled
	}
	out, err := c.doSearchMulti(ctx, title, year)
	if err != nil {
		return nil, err
	}
	found := candidatesOf(out, kind)
	return found[:min(len(found), maxTitles)], nil
}

// candidatesOf keeps the movie/tv entries of a multi results page (only kind,
// when set) in TMDB's order.
func candidatesOf(out *multiSearchResp, kind string) []Match {
	found := make([]Match, 0, len(out.Results))
	for _, r := range out.Results {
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
