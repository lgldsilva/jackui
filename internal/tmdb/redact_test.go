package tmdb

import (
	"context"
	"errors"
	"net/http"
	"net/url"
	"strings"
	"testing"
)

type downTransport struct{ err error }

func (d downTransport) RoundTrip(*http.Request) (*http.Response, error) { return nil, d.err }

// TMDB takes its key in the query, and these errors reach logs and API answers.
func TestErrorsNeverCarryTheAPIKey(t *testing.T) {
	const key = "FAKE/key+123"
	cause := errors.New("network is unreachable")
	c := &Client{apiKey: key, http: &http.Client{Transport: downTransport{cause}}}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	calls := map[string]func() error{
		"trending":        func() error { _, err := c.fetchTrendingPage(ctx, 1); return err },
		"search":          func() error { _, err := c.doSearchMulti(ctx, "x", 0); return err },
		"discover":        func() error { _, err := c.fetchDiscoverPage(ctx, "movie", url.Values{"api_key": {key}}); return err },
		"genres":          func() error { _, err := c.fetchGenres(ctx, "tv"); return err },
		"recommendations": func() error { _, err := c.Recommendations(ctx, "tv", 1); return err },
		"videos":          func() error { _, err := c.Videos(ctx, "tv", 1); return err },
		"episodes":        func() error { _, err := c.ReleasedEpisodes(ctx, 1); return err },
	}
	for name, call := range calls {
		err := call()
		if !errors.Is(err, cause) {
			t.Errorf("%s: %v lost its cause", name, err)
			continue
		}
		if msg := err.Error(); strings.Contains(msg, key) || strings.Contains(msg, url.QueryEscape(key)) || strings.Contains(msg, "api_key") {
			t.Errorf("%s leaks the key: %v", name, err)
		}
	}
}
