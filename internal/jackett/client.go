package jackett

import (
	"context"
	"encoding/json"
	"encoding/xml"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/lgldsilva/jackui/internal/dbutil"
	"github.com/lgldsilva/jackui/internal/httpretry"
)

const (
	errFailedToCreateRequest = "failed to create request: %w"
	torznabAPIEndpoint       = "/api/v2.0/indexers/all/results/torznab/api"

	// maxConcurrentIndexerSearches bounds how many indexers StreamSearch queries
	// at once. Jackett commonly has 50-100 configured indexers; firing them ALL in
	// parallel saturates Jackett (it then serializes the upstream tracker calls),
	// so many indexers exceed perIndexerTimeout and are silently dropped — the
	// "Jackett has N trackers but JackUI only shows ~7" bug. A modest cap keeps
	// Jackett responsive so even slow private trackers finish inside the timeout.
	maxConcurrentIndexerSearches = 12
	defaultIndexerTimeout        = 30 * time.Second

	// Response size caps. Jackett usually runs on the user's LAN, but it is
	// still an external process — a crashed or misbehaving instance must not
	// make us buffer an unbounded body in memory.
	maxSearchResponseBytes   = 16 << 20 // search result payloads (Search / SearchOnIndexer)
	maxIndexersResponseBytes = 4 << 20  // indexer lists (JSON /api/v2.0/indexers and torznab XML)
	maxErrorBodyBytes        = 8 << 10  // error bodies echoed into error strings
)

// readCapped reads a response body with a hard cap: it reads max+1 bytes so an
// oversized payload fails loudly with an explicit error instead of surfacing
// later as a confusing truncated-JSON/XML decode error.
func readCapped(body io.Reader, max int64, what string) ([]byte, error) {
	data, err := io.ReadAll(io.LimitReader(body, max+1))
	if err != nil {
		return nil, err
	}
	if int64(len(data)) > max {
		return nil, fmt.Errorf("jackett %s response exceeds %d bytes", what, max)
	}
	return data, nil
}

type Client struct {
	// mu guards url/apiKey: PUT /api/config swaps them while searches run.
	mu          sync.RWMutex
	url         string
	apiKey      string
	http        *http.Client
	searchCache *searchCache
	endpointGen atomic.Uint64
	quiet       quietIndexers
}

// Endpoint returns the current Jackett base URL and API key as one consistent
// pair (never the new URL with the old key mid-update).
func (c *Client) Endpoint() (baseURL, apiKey string) {
	c.mu.RLock()
	defer c.mu.RUnlock()
	return c.url, c.apiKey
}

// SetEndpoint atomically replaces the Jackett base URL and API key.
func (c *Client) SetEndpoint(baseURL, apiKey string) {
	c.mu.Lock()
	c.url = strings.TrimRight(baseURL, "/")
	c.apiKey = apiKey
	c.endpointGen.Add(1)
	if c.searchCache != nil {
		c.searchCache.clear()
	}
	c.mu.Unlock()
	c.quiet.clear()
}

// stripAPIKey removes the apikey query param from a Jackett download link before
// it's handed to the browser — the key must not travel client-side. The streamer
// re-injects it server-side when fetching (see streamer.addFromTorrentURL).
func stripAPIKey(link string) string {
	if link == "" {
		return link
	}
	u, err := url.Parse(link)
	if err != nil {
		return link
	}
	q := u.Query()
	if q.Get("apikey") == "" {
		return link
	}
	q.Del("apikey")
	u.RawQuery = q.Encode()
	return u.String()
}

type Result struct {
	Title       string `json:"title"`
	Tracker     string `json:"tracker"`
	TrackerID   string `json:"trackerId"`
	CategoryID  int    `json:"categoryId"`
	Category    string `json:"category"`
	Size        int64  `json:"size"`
	Seeders     int    `json:"seeders"`
	Leechers    int    `json:"leechers"`
	Age         string `json:"age"`
	MagnetURI   string `json:"magnetUri"`
	Link        string `json:"link"`
	InfoHash    string `json:"infoHash"`
	PublishDate string `json:"publishDate"`
}

type Indexer struct {
	ID          string `json:"id"`
	Name        string `json:"name"`
	Description string `json:"description"`
	Language    string `json:"language"`
	Type        string `json:"type"`
	Configured  bool   `json:"configured"`
}

// jackettResponse is the raw API response
type jackettResponse struct {
	Results []jackettResult `json:"Results"`
}

type jackettResult struct {
	Title        string  `json:"Title"`
	Tracker      string  `json:"Tracker"`
	TrackerId    string  `json:"TrackerId"`
	CategoryDesc string  `json:"CategoryDesc"`
	Category     []int   `json:"Category"`
	Size         int64   `json:"Size"`
	Seeders      int     `json:"Seeders"`
	Peers        int     `json:"Peers"`
	MagnetUri    string  `json:"MagnetUri"`
	Link         string  `json:"Link"`
	InfoHash     string  `json:"InfoHash"`
	PublishDate  string  `json:"PublishDate"`
	Gain         float64 `json:"Gain"`
}

type jackettIndexer struct {
	ID          string `json:"id"`
	Name        string `json:"name"`
	Description string `json:"description"`
	Language    string `json:"language"`
	Type        string `json:"type"`
	Configured  bool   `json:"configured"`
}

func New(apiURL, apiKey string) *Client {
	return &Client{
		url:         strings.TrimRight(apiURL, "/"),
		apiKey:      apiKey,
		http:        &http.Client{Timeout: 150 * time.Second},
		searchCache: newSearchCache(searchCacheTTL, searchCacheMaxEntries),
	}
}

func (c *Client) Search(query, category string, indexers []string) ([]Result, error) {
	return c.SearchContext(context.Background(), query, category, indexers)
}

// SearchContext is Search bound to ctx: cancelling it aborts the in-flight
// request and the retry backoff (a search can otherwise take minutes).
// Identical queries within searchCacheTTL are served from a bounded in-memory
// cache and concurrent duplicates are coalesced via singleflight.
func (c *Client) SearchContext(ctx context.Context, query, category string, indexers []string) ([]Result, error) {
	c.mu.RLock()
	base, apiKey, gen := c.url, c.apiKey, c.endpointGen.Load()
	c.mu.RUnlock()
	if c.searchCache == nil {
		return c.searchLive(ctx, base, apiKey, query, category, indexers)
	}
	key := fmt.Sprintf("%d\x00%s", gen, searchCacheKey(base, query, category, indexers))
	return c.searchCache.do(ctx, key, gen, func(sharedCtx context.Context) ([]Result, error) {
		return c.searchLive(sharedCtx, base, apiKey, query, category, indexers)
	})
}

func (c *Client) searchLive(ctx context.Context, base, apiKey, query, category string, indexers []string) ([]Result, error) {
	indexer := "all"
	if len(indexers) > 0 && indexers[0] != "" && indexers[0] != "all" {
		indexer = strings.Join(indexers, ",")
	}

	endpoint := fmt.Sprintf("%s/api/v2.0/indexers/%s/results", base, url.PathEscape(indexer))

	req, err := http.NewRequestWithContext(ctx, "GET", endpoint, nil)
	if err != nil {
		return nil, fmt.Errorf(errFailedToCreateRequest, httpretry.RedactURL(err))
	}

	q := req.URL.Query()
	q.Set("apikey", apiKey)
	q.Set("Query", query)
	if category != "" && category != "all" {
		q.Set("Category[]", category)
	}
	req.URL.RawQuery = q.Encode()

	resp, err := httpretry.Do(req.Context(), c.http, req, httpretry.Policy{})
	if err != nil {
		return nil, fmt.Errorf("failed to call Jackett API: %w", err)
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("jackett API returned %d: %s", resp.StatusCode, errorBody(resp.Body, apiKey))
	}

	body, err := readCapped(resp.Body, maxSearchResponseBytes, "search")
	if err != nil {
		return nil, fmt.Errorf("failed to read Jackett response: %w", err)
	}
	var jackResp jackettResponse
	if err := json.Unmarshal(body, &jackResp); err != nil {
		return nil, fmt.Errorf("failed to decode Jackett response: %w", err)
	}

	results := make([]Result, 0, len(jackResp.Results))
	for _, r := range jackResp.Results {
		categoryID := 0
		if len(r.Category) > 0 {
			categoryID = r.Category[0]
		}

		age := formatAge(r.PublishDate)

		results = append(results, Result{
			Title:       r.Title,
			Tracker:     r.Tracker,
			TrackerID:   r.TrackerId,
			CategoryID:  categoryID,
			Category:    r.CategoryDesc,
			Size:        r.Size,
			Seeders:     r.Seeders,
			Leechers:    r.Peers - r.Seeders,
			Age:         age,
			MagnetURI:   r.MagnetUri,
			Link:        stripAPIKey(r.Link),
			InfoHash:    CanonicalInfoHash(r.InfoHash, r.MagnetUri),
			PublishDate: r.PublishDate,
		})
	}

	return results, nil
}

func (c *Client) GetIndexers() ([]Indexer, error) {
	base, apiKey := c.Endpoint()
	// Jackett's /api/v2.0/indexers only works for admin-cookie sessions; with
	// apikey-only auth it returns 302 → /UI/Login. We try once, but if we hit
	// the login redirect we return an empty list (not an error) so the frontend
	// degrades gracefully into "search-all-indexers" mode without breaking.
	req, err := http.NewRequest("GET", fmt.Sprintf("%s/api/v2.0/indexers", base), nil)
	if err != nil {
		return nil, fmt.Errorf(errFailedToCreateRequest, httpretry.RedactURL(err))
	}

	q := req.URL.Query()
	q.Set("apikey", apiKey)
	q.Set("configured", "true")
	req.URL.RawQuery = q.Encode()

	noFollow := &http.Client{
		Timeout: c.http.Timeout,
		CheckRedirect: func(*http.Request, []*http.Request) error {
			return http.ErrUseLastResponse
		},
	}
	resp, err := httpretry.Do(req.Context(), noFollow, req, httpretry.Policy{})
	if err != nil {
		return nil, fmt.Errorf("failed to call Jackett API: %w", err)
	}
	defer resp.Body.Close()

	if resp.StatusCode == http.StatusFound || resp.StatusCode == http.StatusMovedPermanently {
		// Jackett requires admin login for this endpoint — return empty list as
		// a deliberate "feature degraded" signal. The UI shows a hint.
		return []Indexer{}, nil
	}
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("jackett API returned %d: %s", resp.StatusCode, errorBody(resp.Body, apiKey))
	}

	body, err := readCapped(resp.Body, maxIndexersResponseBytes, "indexers")
	if err != nil {
		return nil, fmt.Errorf("failed to read indexers response: %w", err)
	}
	var rawIndexers []jackettIndexer
	if err := json.Unmarshal(body, &rawIndexers); err != nil {
		return nil, fmt.Errorf("failed to decode indexers response: %w", err)
	}

	indexers := make([]Indexer, 0, len(rawIndexers))
	for _, ri := range rawIndexers {
		if ri.Configured {
			indexers = append(indexers, Indexer(ri))
		}
	}

	return indexers, nil
}

// TestConnection probes Jackett to confirm URL + apikey are valid.
//
// We deliberately hit the torznab caps endpoint (`/api/v2.0/indexers/all/results/torznab/api?t=caps`)
// instead of `/api/v2.0/indexers`. Recent Jackett versions only allow the latter
// after an admin login (the apikey alone gets redirected to /UI/Login), but the
// torznab path always honors apikey — so it's the right "is Jackett reachable +
// authorized" probe. A 200 means everything works; 302 means we hit the login
// redirect (key invalid or Jackett misconfigured); other codes are real errors.
func (c *Client) TestConnection() error {
	base, apiKey := c.Endpoint()
	endpoint := base + torznabAPIEndpoint
	req, err := http.NewRequest("GET", endpoint, nil)
	if err != nil {
		return fmt.Errorf(errFailedToCreateRequest, httpretry.RedactURL(err))
	}
	q := req.URL.Query()
	q.Set("apikey", apiKey)
	q.Set("t", "caps")
	req.URL.RawQuery = q.Encode()

	// Don't follow the auth-redirect — if Jackett wants login, we want to know.
	httpClient := &http.Client{
		Timeout: c.http.Timeout,
		CheckRedirect: func(*http.Request, []*http.Request) error {
			return http.ErrUseLastResponse
		},
	}

	resp, err := httpClient.Do(req)
	if err != nil {
		return fmt.Errorf("connection failed: %w", httpretry.RedactURL(err))
	}
	defer resp.Body.Close()

	switch resp.StatusCode {
	case http.StatusOK:
		return nil
	case http.StatusFound, http.StatusMovedPermanently:
		return fmt.Errorf("invalid API key (Jackett redirected to login)")
	case http.StatusForbidden, http.StatusUnauthorized:
		return fmt.Errorf("invalid API key")
	default:
		return fmt.Errorf("unexpected status: %d", resp.StatusCode)
	}
}

// ─── Per-indexer streaming search ────────────────────────────────────────────
//
// Background: /api/v2.0/indexers/all/results blocks until EVERY configured indexer
// responds (or times out internally). For 100+ indexers this is ~100s before
// any client sees results. We can do better by querying each indexer concurrently
// and emitting their hits via a callback as soon as each finishes.

// listIndexersResponse mirrors the XML returned by /torznab/api?t=indexers
type listIndexersResponse struct {
	XMLName  xml.Name `xml:"indexers"`
	Indexers []struct {
		ID         string `xml:"id,attr"`
		Configured string `xml:"configured,attr"`
		Title      string `xml:"title"`
		Language   string `xml:"language"`
		Type       string `xml:"type"`
	} `xml:"indexer"`
}

// torznabError is Jackett's torznab error envelope, returned with HTTP **200**
// (not a 4xx/5xx): `<error code="100" description="Invalid API Key" />`. Without
// detecting it the XML decode of `<indexers>` failed with the opaque
// "expected element type <indexers> but have <error>" — hiding the real reason
// (bad key, Jackett mid-restart) behind a cryptic "search error".
type torznabError struct {
	XMLName     xml.Name `xml:"error"`
	Code        string   `xml:"code,attr"`
	Description string   `xml:"description,attr"`
}

// torznabErrorFromBody returns a legible error when body is a torznab `<error>`
// envelope, else nil (body is presumably the expected payload). xml.Unmarshal
// into torznabError only succeeds when the root element is literally `<error>`.
func torznabErrorFromBody(body []byte) error {
	var e torznabError
	if xml.Unmarshal(body, &e) != nil || e.XMLName.Local != "error" {
		return nil
	}
	if e.Description != "" {
		return fmt.Errorf("jackett error %s: %s", e.Code, e.Description)
	}
	return fmt.Errorf("jackett error code %s", e.Code)
}

// listIndexersRetries retries the indexers list a few times: it is the gateway to
// EVERY search (StreamSearch calls it first), and Jackett intermittently answers a
// transient torznab `<error>` (e.g. while it reloads an indexer) that clears on a
// retry — without this a single hiccup fails the whole search. HTTP/transport
// failures are NOT retried here (httpretry already owns those, and a 4xx/5xx or a
// bad key won't fix itself); only the app-level `<error>`/decode cases are.
const (
	listIndexersRetries    = 3
	listIndexersRetryDelay = 300 * time.Millisecond
)

// fetchIndexers does one t=indexers request. `retryable` marks the transient
// app-level failures (torznab <error>, malformed XML) worth another attempt.
func (c *Client) fetchIndexers(ctx context.Context) (out []Indexer, retryable bool, err error) {
	base, apiKey := c.Endpoint()
	endpoint := base + torznabAPIEndpoint
	req, err := http.NewRequestWithContext(ctx, "GET", endpoint, nil)
	if err != nil {
		return nil, false, fmt.Errorf("build request: %w", httpretry.RedactURL(err))
	}
	q := req.URL.Query()
	q.Set("apikey", apiKey)
	q.Set("t", "indexers")
	q.Set("configured", "true")
	req.URL.RawQuery = q.Encode()

	resp, err := httpretry.Do(req.Context(), c.http, req, httpretry.Policy{})
	if err != nil {
		return nil, false, fmt.Errorf("list indexers: %w", err)
	}
	defer resp.Body.Close()
	body, err := readCapped(resp.Body, maxIndexersResponseBytes, "indexers")
	if err != nil {
		return nil, false, fmt.Errorf("read indexers body: %w", err)
	}
	if resp.StatusCode != http.StatusOK {
		return nil, false, fmt.Errorf("list indexers returned %d: %s", resp.StatusCode, maskKey(string(body), apiKey))
	}
	if terr := torznabErrorFromBody(body); terr != nil {
		return nil, true, errors.New(maskKey(terr.Error(), apiKey))
	}

	var parsed listIndexersResponse
	if err := xml.Unmarshal(body, &parsed); err != nil {
		return nil, true, fmt.Errorf("decode indexers xml: %w", err)
	}

	out = make([]Indexer, 0, len(parsed.Indexers))
	for _, idx := range parsed.Indexers {
		if idx.Configured != "true" {
			continue
		}
		out = append(out, Indexer{
			ID:         idx.ID,
			Name:       idx.Title,
			Language:   idx.Language,
			Type:       idx.Type,
			Configured: true,
		})
	}
	return out, false, nil
}

// ListIndexers returns the configured indexers via Jackett's torznab `t=indexers`
// endpoint (works with the API key, no admin cookie). Retries a transient Jackett
// failure (see listIndexersRetries) so a momentary hiccup doesn't fail the search.
func (c *Client) ListIndexers() ([]Indexer, error) {
	return c.listIndexers(context.Background())
}

// ListIndexersContext is ListIndexers bound to the caller's context.
func (c *Client) ListIndexersContext(ctx context.Context) ([]Indexer, error) {
	return c.listIndexers(ctx)
}

func (c *Client) listIndexers(ctx context.Context) ([]Indexer, error) {
	var lastErr error
	for attempt := 0; attempt < listIndexersRetries; attempt++ {
		if attempt > 0 {
			select {
			case <-time.After(listIndexersRetryDelay):
			case <-ctx.Done():
				return nil, ctx.Err()
			}
		}
		out, retryable, err := c.fetchIndexers(ctx)
		if err == nil {
			return out, nil
		}
		lastErr = err
		if !retryable {
			break
		}
	}
	return nil, lastErr
}

// SearchOnIndexer queries one specific indexer (by id). Used for parallel fan-out.
func (c *Client) SearchOnIndexer(ctx context.Context, indexerID, query, category string) ([]Result, error) {
	base, apiKey := c.Endpoint()
	endpoint := fmt.Sprintf("%s/api/v2.0/indexers/%s/results", base, url.PathEscape(indexerID))
	req, err := http.NewRequestWithContext(ctx, "GET", endpoint, nil)
	if err != nil {
		return nil, fmt.Errorf("build request: %w", httpretry.RedactURL(err))
	}
	q := req.URL.Query()
	q.Set("apikey", apiKey)
	q.Set("Query", query)
	if category != "" && category != "all" {
		q.Set("Category[]", category)
	}
	req.URL.RawQuery = q.Encode()

	resp, err := httpretry.Do(req.Context(), c.http, req, httpretry.Policy{})
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("indexer %s returned %d", indexerID, resp.StatusCode)
	}

	body, err := readCapped(resp.Body, maxSearchResponseBytes, "search")
	if err != nil {
		return nil, fmt.Errorf("read response: %w", err)
	}
	var jackResp jackettResponse
	if err := json.Unmarshal(body, &jackResp); err != nil {
		return nil, fmt.Errorf("decode response: %w", err)
	}

	results := make([]Result, 0, len(jackResp.Results))
	for _, r := range jackResp.Results {
		categoryID := 0
		if len(r.Category) > 0 {
			categoryID = r.Category[0]
		}
		results = append(results, Result{
			Title:       r.Title,
			Tracker:     r.Tracker,
			TrackerID:   r.TrackerId,
			CategoryID:  categoryID,
			Category:    r.CategoryDesc,
			Size:        r.Size,
			Seeders:     r.Seeders,
			Leechers:    r.Peers - r.Seeders,
			Age:         formatAge(r.PublishDate),
			MagnetURI:   r.MagnetUri,
			Link:        stripAPIKey(r.Link),
			InfoHash:    CanonicalInfoHash(r.InfoHash, r.MagnetUri),
			PublishDate: r.PublishDate,
		})
	}
	return results, nil
}

// IndexerHit is what the streaming search callback receives per indexer.
// One IndexerHit means one indexer is finished (or failed) — emit its results.
type IndexerHit struct {
	IndexerID   string
	IndexerName string
	Results     []Result
	Err         error
	Duration    time.Duration
}

// StreamSearch fires concurrent queries to every configured indexer (or a filtered subset).
// Invokes `onHit` from a single goroutine as each indexer finishes. Blocks until all done or ctx cancels.
//
// `indexers` filters which to query; empty or ["all"] means every configured indexer.
// `perIndexerTimeout` caps each individual query (default 30s); slow indexers don't block the rest.
func (c *Client) StreamSearch(
	ctx context.Context,
	query, category string,
	indexers []string,
	perIndexerTimeout time.Duration,
	onHit func(IndexerHit),
) error {
	if perIndexerTimeout == 0 {
		perIndexerTimeout = defaultIndexerTimeout
	}
	targets, err := c.searchTargets(ctx, indexers)
	if err != nil {
		return err
	}
	c.searchEach(ctx, query, category, targets, perIndexerTimeout, onHit)
	return nil
}

// searchTargets lists the configured indexers among those asked for.
func (c *Client) searchTargets(ctx context.Context, indexers []string) ([]Indexer, error) {
	all, err := c.listIndexers(ctx)
	if err != nil {
		return nil, fmt.Errorf("list indexers: %w", err)
	}

	// Filter if user picked specific indexers
	want := make(map[string]bool)
	if len(indexers) > 0 && indexers[0] != "all" && indexers[0] != "" {
		for _, id := range indexers {
			want[id] = true
		}
	}
	targets := make([]Indexer, 0, len(all))
	for _, idx := range all {
		if len(want) == 0 || want[idx.ID] {
			targets = append(targets, idx)
		}
	}
	return targets, nil
}

func (c *Client) searchEach(ctx context.Context, query, category string, targets []Indexer, perIndexerTimeout time.Duration, onHit func(IndexerHit)) {
	// Serializing onHit avoids races in the caller
	var mu sync.Mutex
	emit := func(h IndexerHit) {
		mu.Lock()
		defer mu.Unlock()
		onHit(h)
	}

	// Bound concurrency with a semaphore so we don't saturate Jackett (see
	// maxConcurrentIndexerSearches). Without this, all targets fire at once and the
	// slow ones time out and vanish from the results.
	sem := make(chan struct{}, maxConcurrentIndexerSearches)
	var wg sync.WaitGroup
	for _, idx := range targets {
		wg.Add(1)
		go func(idx Indexer) {
			defer wg.Done()
			// Acquire a slot (or bail if the caller's context is already done). The
			// per-indexer timeout starts only AFTER we hold a slot, so time spent
			// queued behind other indexers doesn't eat into this indexer's budget.
			select {
			case sem <- struct{}{}:
				defer func() { <-sem }()
			case <-ctx.Done():
				emit(IndexerHit{IndexerID: idx.ID, IndexerName: idx.Name, Err: ctx.Err()})
				return
			}
			t0 := time.Now()
			ictx, cancel := context.WithTimeout(ctx, perIndexerTimeout)
			defer cancel()
			results, err := c.SearchOnIndexer(ictx, idx.ID, query, category)
			emit(IndexerHit{
				IndexerID:   idx.ID,
				IndexerName: idx.Name,
				Results:     results,
				Err:         err,
				Duration:    time.Since(t0),
			})
		}(idx)
	}
	wg.Wait()
}

func formatAge(publishDate string) string {
	if publishDate == "" {
		return "unknown"
	}

	formats := []string{
		time.RFC3339,
		"2006-01-02T15:04:05Z",
		"2006-01-02T15:04:05",
		dbutil.TimeFormat,
	}

	var t time.Time
	var parseErr error
	for _, format := range formats {
		t, parseErr = time.Parse(format, publishDate)
		if parseErr == nil {
			break
		}
	}

	if parseErr != nil {
		return publishDate
	}

	diff := time.Since(t)
	switch {
	case diff < time.Hour:
		return fmt.Sprintf("%dm ago", int(diff.Minutes()))
	case diff < 24*time.Hour:
		return fmt.Sprintf("%dh ago", int(diff.Hours()))
	case diff < 7*24*time.Hour:
		return fmt.Sprintf("%dd ago", int(diff.Hours()/24))
	case diff < 30*24*time.Hour:
		return fmt.Sprintf("%dw ago", int(diff.Hours()/(24*7)))
	case diff < 365*24*time.Hour:
		return fmt.Sprintf("%dmo ago", int(diff.Hours()/(24*30)))
	default:
		return fmt.Sprintf("%dy ago", int(diff.Hours()/(24*365)))
	}
}
