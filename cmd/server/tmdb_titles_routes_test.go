package main

import (
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/lgldsilva/jackui/internal/auth"
	"github.com/lgldsilva/jackui/internal/config"
	"github.com/lgldsilva/jackui/internal/mailer"
	"github.com/lgldsilva/jackui/internal/streamer"
	"github.com/lgldsilva/jackui/internal/tmdb"
	"github.com/lgldsilva/jackui/internal/transcode"
)

// tmdbFake routes a TMDB client's calls to a fake server, keeping TMDB's own
// path and query.
type tmdbFake struct{ base string }

func (f tmdbFake) RoundTrip(r *http.Request) (*http.Response, error) {
	req, err := http.NewRequestWithContext(r.Context(), r.Method, f.base+r.URL.RequestURI(), nil)
	if err != nil {
		return nil, err
	}
	return http.DefaultTransport.RoundTrip(req)
}

func fakeTMDB(t *testing.T, fn http.HandlerFunc) *tmdb.Client {
	t.Helper()
	srv := httptest.NewServer(fn)
	t.Cleanup(srv.Close)
	c, err := tmdb.New("testkey", "", nil)
	if err != nil {
		t.Fatal(err)
	}
	c.SetTransport(tmdbFake{srv.URL})
	return c
}

// titlesRouter is the production router over a fake TMDB, with a user's token.
func titlesRouter(t *testing.T, c *tmdb.Client) (*gin.Engine, string) {
	t.Helper()
	mgr, err := transcode.NewHLSManager(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(mgr.Stop)
	tm := auth.NewTokenManager([]byte("test-secret-0123456789abcdef0123"), 15*time.Minute)
	deps := &appDeps{
		cfg:        &config.Config{Auth: config.AuthConfig{Enabled: true}},
		mlr:        mailer.New(config.SMTPConfig{}),
		streamSrv:  streamer.NewForTesting(),
		hlsMgr:     mgr,
		tokenMgr:   tm,
		tmdbClient: c,
	}
	tok, _, _ := tm.SignAccess(&auth.User{ID: 7, Username: "ana", Role: auth.RoleUser})
	return setupRouter(deps), tok
}

func titlesServe(r http.Handler, method, path, tok, body string) *httptest.ResponseRecorder {
	req := httptest.NewRequest(method, path, strings.NewReader(body))
	if tok != "" {
		req.Header.Set("Authorization", "Bearer "+tok)
	}
	w := httptest.NewRecorder()
	r.ServeHTTP(w, req)
	return w
}

const (
	routeTitles     = "/api/tmdb/titles"
	routeTitlesImdb = "/api/tmdb/titles/:kind/:id/imdb"
)

// The real router, handlers and client in front of a fake TMDB that checks what
// it is asked and answers the namesake by the year.
func TestTmdbTitlesRoutesAskTheCatalogAsTyped(t *testing.T) {
	var asked []string
	c := fakeTMDB(t, func(w http.ResponseWriter, r *http.Request) {
		q := r.URL.Query()
		asked = append(asked, r.URL.RequestURI())
		switch r.URL.Path {
		case "/3/search/multi":
			id, year := 1, "2019"
			if y := q.Get("year"); y == "1984" || y == "2021" {
				id, year = map[string]int{"1984": 15121, "2021": 438631}[y], y
			}
			_, _ = fmt.Fprintf(w, `{"results":[{"id":%d,"title":%q,"release_date":"%s-01-01","media_type":"movie"}]}`, id, q.Get("query"), year)
		case "/3/search/movie":
			_, _ = fmt.Fprintf(w, `{"results":[{"id":15121,"title":%q,"release_date":"1984-12-14"}]}`, q.Get("query"))
		case "/3/search/tv":
			_, _ = fmt.Fprintf(w, `{"results":[{"id":2316,"name":%q,"first_air_date":"2005-03-24"}]}`, q.Get("query"))
		case "/3/movie/15121/external_ids":
			_, _ = io.WriteString(w, `{"imdb_id":"tt0083658"}`)
		case "/3/tv/1399/external_ids":
			_, _ = io.WriteString(w, `{"id":1399}`)
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	})
	r, tok := titlesRouter(t, c)
	checkCatalogTitles(t, r, tok)
	if want := []string{
		"/3/search/multi?api_key=testkey&include_adult=false&language=pt-BR&query=Duna&year=1984",
		"/3/search/multi?api_key=testkey&include_adult=false&language=pt-BR&query=Duna&year=2021",
		"/3/search/movie?api_key=testkey&include_adult=false&language=pt-BR&query=Duna&year=1984",
		"/3/search/tv?api_key=testkey&include_adult=false&language=pt-BR&page=1&query=The+Office",
		"/3/search/multi?api_key=testkey&include_adult=false&language=pt-BR&query=1917",
		"/3/search/multi?api_key=testkey&include_adult=false&language=pt-BR&query=Blade+Runner+2049",
	}; !slices.Equal(asked, want) {
		t.Fatalf("asked %q, want %q", asked, want)
	}

	checkCatalogImdbIDs(t, r, tok)

	// Bad input never reaches TMDB; a missing token never reaches the handler.
	asked = nil
	for _, c := range []struct{ method, path, body string }{
		{http.MethodPost, routeTitles, `{"query":"x","kind":"film"}`},
		{http.MethodPost, routeTitles, `not json`},
		{http.MethodGet, "/api/tmdb/titles/film/1/imdb", ""},
		{http.MethodGet, "/api/tmdb/titles/movie/0/imdb", ""},
	} {
		if w := titlesServe(r, c.method, c.path, tok, c.body); w.Code != http.StatusBadRequest {
			t.Errorf("%s %s %s: got %d %s, want 400", c.method, c.path, c.body, w.Code, w.Body)
		}
	}
	if w := titlesServe(r, http.MethodPost, routeTitles, "", `{"query":"x"}`); w.Code != http.StatusUnauthorized {
		t.Errorf("without a token got %d, want 401", w.Code)
	}
	if len(asked) != 0 {
		t.Fatalf("bad input reached TMDB: %q", asked)
	}
}

func checkCatalogTitles(t *testing.T, r http.Handler, tok string) {
	t.Helper()
	for _, tc := range []struct {
		body   string
		wantID int
	}{
		{`{"query":"Duna","year":1984}`, 15121},
		{`{"query":"Duna","year":2021}`, 438631},
		{`{"query":"Duna","year":1984,"kind":"movie"}`, 15121},
		{`{"query":"The Office","kind":"tv"}`, 2316},
		{`{"query":"1917"}`, 1},
		{`{"query":"Blade Runner 2049"}`, 1},
	} {
		w := titlesServe(r, http.MethodPost, routeTitles, tok, tc.body)
		var got []tmdb.Match
		if w.Code != http.StatusOK || json.Unmarshal(w.Body.Bytes(), &got) != nil || len(got) != 1 || got[0].TmdbID != tc.wantID {
			t.Fatalf("%s: got %d %s", tc.body, w.Code, w.Body)
		}
	}
}

func checkCatalogImdbIDs(t *testing.T, r http.Handler, tok string) {
	t.Helper()
	if w := titlesServe(r, http.MethodGet, "/api/tmdb/titles/movie/15121/imdb", tok, ""); w.Code != http.StatusOK || strings.TrimSpace(w.Body.String()) != `{"imdbId":"tt0083658"}` {
		t.Fatalf("imdb got %d %s", w.Code, w.Body)
	}
	if w := titlesServe(r, http.MethodGet, "/api/tmdb/titles/tv/1399/imdb", tok, ""); w.Code != http.StatusOK || strings.TrimSpace(w.Body.String()) != `{"imdbId":""}` {
		t.Fatalf("a show without an id got %d %s", w.Code, w.Body)
	}
	// An unknown title is an upstream error, never an empty id.
	if w := titlesServe(r, http.MethodGet, "/api/tmdb/titles/movie/999/imdb", tok, ""); w.Code != http.StatusBadGateway {
		t.Fatalf("an unknown title got %d %s, want 502", w.Code, w.Body)
	}
}

func TestTmdbTitlesRoutesWithoutAKeyAnswer503(t *testing.T) {
	c, err := tmdb.New("", "", nil)
	if err != nil {
		t.Fatal(err)
	}
	r, tok := titlesRouter(t, c)
	if w := titlesServe(r, http.MethodPost, routeTitles, tok, `{"query":"Duna"}`); w.Code != http.StatusServiceUnavailable {
		t.Fatalf("titles got %d %s, want 503", w.Code, w.Body)
	}
	if w := titlesServe(r, http.MethodGet, "/api/tmdb/titles/movie/15121/imdb", tok, ""); w.Code != http.StatusServiceUnavailable {
		t.Fatalf("imdb got %d %s, want 503", w.Code, w.Body)
	}
}

const (
	okTitle      = "Kptm Aprovado 9c1b"
	failTitle    = "Zqxv Sentinela 7f3a"
	logRequestID = "01239c1b456789abcdef7f3a01234567"
)

func titleLeak(s string) string {
	forbidden := []string{
		okTitle, url.QueryEscape(okTitle), url.PathEscape(okTitle), "Kptm", "Aprovado",
		failTitle, url.QueryEscape(failTitle), url.PathEscape(failTitle), "Zqxv", "Sentinela",
	}
	low := strings.ToLower(s)
	for _, tok := range forbidden {
		if strings.Contains(low, strings.ToLower(tok)) {
			return tok
		}
	}
	return ""
}

// The access log records URLs, so the title travels in a body and the IMDb
// route's path carries only ids; an upstream failure must not echo it either.
// Both log formats, checking raw and URL-encoded forms for both 200 and 502 POSTs.
func TestTmdbTitlesKeepTheTitleOutOfTheLogs(t *testing.T) {
	for _, format := range []string{"", "json"} {
		var codes []int
		lines := captureLogger(t, format, func() {
			c := fakeTMDB(t, func(w http.ResponseWriter, r *http.Request) {
				if r.URL.Query().Get("query") == failTitle {
					panic(http.ErrAbortHandler) // the network drops: the error would quote the URL
				}
				_, _ = io.WriteString(w, `{"results":[]}`)
			})
			r, tok := titlesRouter(t, c)
			// A legitimate request id can contain either title's hex suffix.
			withID := http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
				req.Header.Set("X-Request-ID", logRequestID)
				r.ServeHTTP(w, req)
			})
			for _, q := range []string{okTitle, failTitle} {
				w := titlesServe(withID, http.MethodPost, routeTitles, tok, `{"query":"`+q+`","year":1984}`)
				codes = append(codes, w.Code)
				if hit := titleLeak(w.Body.String()); hit != "" {
					t.Errorf("%q: response echoed %q: %s", format, hit, w.Body)
				}
			}
			w := titlesServe(r, http.MethodGet, "/api/tmdb/titles/movie/15121/imdb", tok, "")
			codes = append(codes, w.Code)
		})
		if want := []int{http.StatusOK, http.StatusBadGateway, http.StatusOK}; !slices.Equal(codes, want) {
			t.Fatalf("%q: codes %v, want %v", format, codes, want)
		}
		checkTitleLogs(t, format, lines)
	}
}

func checkTitleLogs(t *testing.T, format string, lines []string) {
	t.Helper()
	if format == "json" && !strings.Contains(strings.Join(lines, "\n"), logRequestID) {
		t.Fatal("expected the test request id in the JSON access log")
	}
	access := 0
	for _, l := range lines {
		if strings.Contains(l, routeTitles) {
			access++
		}
		if hit := titleLeak(l); hit != "" {
			t.Fatalf("%q log leaked %q: %s", format, hit, l)
		}
	}
	if access < 3 {
		t.Fatalf("%q: expected access logs for all three calls, got %d: %q", format, access, lines)
	}
}

// Full router access matrix with the policy inactive and active (requires JACKUI_TEST_DATABASE_URL).
func TestTmdbTitlesAccessActiveAndInactive(t *testing.T) {
	c := fakeTMDB(t, func(w http.ResponseWriter, _ *http.Request) { _, _ = io.WriteString(w, `{"results":[]}`) })
	e := newActiveEnv(t, func(deps *appDeps) { deps.tmdbClient = c })
	tvTok, _, err := e.deps.tokenMgr.SignDeviceAccess(&auth.User{ID: e.ids["caio"], Username: "caio", Role: auth.RoleUser})
	if err != nil {
		t.Fatal(err)
	}
	e.tokens["tv"] = tvTok
	body := `{"query":"Duna"}`
	imdb := "/api/tmdb/titles/movie/15121/imdb"
	check := func(guest int) {
		t.Helper()
		e.want(t, call{"nobody", "POST", routeTitles, body}, http.StatusUnauthorized)
		e.want(t, call{"visita", "POST", routeTitles, body}, http.StatusForbidden) // guests do not POST
		e.want(t, call{"ana", "POST", routeTitles, body}, http.StatusOK)
		e.want(t, call{"root", "POST", routeTitles, body}, http.StatusOK)
		e.want(t, call{"tv", "POST", routeTitles, body}, http.StatusOK)
		e.want(t, call{"nobody", "GET", imdb, ""}, http.StatusUnauthorized)
		e.want(t, call{"visita", "GET", imdb, ""}, guest)
		e.want(t, call{"ana", "GET", imdb, ""}, http.StatusOK)
		e.want(t, call{"tv", "GET", imdb, ""}, http.StatusOK)
	}
	check(http.StatusOK)
	e.activate(t)
	check(http.StatusForbidden) // guests hold no Search grant under the policy

	// Deny Search for bia (user) and caio (paired device) → 403 once the policy is active.
	e.want(t, call{"root", "PUT", "/api/auth/users/" + jsonInt(e.ids["bia"]) + "/permissions", `{"version":0,"overrides":{"search":false}}`}, http.StatusOK)
	e.want(t, call{"bia", "POST", routeTitles, body}, http.StatusForbidden)
	e.want(t, call{"bia", "GET", imdb, ""}, http.StatusForbidden)
	e.want(t, call{"root", "PUT", "/api/auth/users/" + jsonInt(e.ids["caio"]) + "/permissions", `{"version":0,"overrides":{"search":false}}`}, http.StatusOK)
	e.want(t, call{"tv", "POST", routeTitles, body}, http.StatusForbidden)
	e.want(t, call{"tv", "GET", imdb, ""}, http.StatusForbidden)
}
