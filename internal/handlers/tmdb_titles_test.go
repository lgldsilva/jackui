package handlers

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/lgldsilva/jackui/internal/auth"
	"github.com/lgldsilva/jackui/internal/handlers/chat"
	"github.com/lgldsilva/jackui/internal/handlers/httpshared"
	"github.com/lgldsilva/jackui/internal/middleware"
	"github.com/lgldsilva/jackui/internal/tmdb"
)

type (
	titlesSearch func(context.Context, string, int, string) ([]tmdb.Match, error)
	titlesImdb   func(context.Context, string, int) (string, error)
)

const (
	routeTitles     = "/api/tmdb/titles"
	routeTitlesImdb = "/api/tmdb/titles/:kind/:id/imdb"
)

// titlesRouter wires both routes behind auth and the body cap like the server.
func titlesRouter(t *testing.T, search titlesSearch, imdb titlesImdb) (*gin.Engine, *auth.TokenManager) {
	t.Helper()
	gin.SetMode(gin.TestMode)
	tm := auth.NewTokenManager([]byte("test-secret-0123456789abcdef0123"), 15*time.Minute)
	l := chat.NewCatalogLimiter()
	r := gin.New()
	api := r.Group("/api", auth.Required(tm), auth.GuestRestrict())
	api.POST("/tmdb/titles", middleware.BodyLimit(MaxTmdbTitlesBody, nil), TmdbTitles(search, l))
	api.GET("/tmdb/titles/:kind/:id/imdb", TmdbImdbID(imdb, l))
	return r, tm
}

func titlesUser(t *testing.T, tm *auth.TokenManager, uid int, role auth.Role) string {
	t.Helper()
	tok, _, err := tm.SignAccess(&auth.User{ID: uid, Username: "u" + strings.Repeat("x", uid), Role: role})
	if err != nil {
		t.Fatal(err)
	}
	return tok
}

func titlesCall(r *gin.Engine, method, path, tok, body string) *httptest.ResponseRecorder {
	req := httptest.NewRequest(method, path, strings.NewReader(body))
	if tok != "" {
		req.Header.Set("Authorization", "Bearer "+tok)
	}
	w := httptest.NewRecorder()
	r.ServeHTTP(w, req)
	return w
}

type titlesAsk struct {
	title string
	year  int
	kind  string
}

func TestTmdbTitlesSendsTheTitleAsTyped(t *testing.T) {
	var asked []titlesAsk
	search := func(_ context.Context, title string, year int, kind string) ([]tmdb.Match, error) {
		asked = append(asked, titlesAsk{title, year, kind})
		return []tmdb.Match{{TmdbID: len(asked), Kind: "movie", Title: title, Year: year}}, nil
	}
	r, tm := titlesRouter(t, search, nil)
	tok := titlesUser(t, tm, 7, auth.RoleUser)
	longest := strings.Repeat("é", maxSeriesQuery)
	for _, bad := range []string{
		``, `{}`, `{"query":""}`, `{"query":"   "}`, `{"query":"` + longest + `é"}`, `{"query":123}`,
		`{"query":"x","year":"1984"}`, `{"query":"x","year":-1}`, `{"query":"x","year":12345}`, `{"query":"x","kind":"film"}`,
	} {
		if w := titlesCall(r, http.MethodPost, routeTitles, tok, bad); w.Code != http.StatusBadRequest {
			t.Errorf("%s: got %d %s, want 400", bad, w.Code, w.Body)
		}
	}
	if len(asked) != 0 {
		t.Fatalf("a bad body reached the catalog: %v", asked)
	}
	for _, good := range []struct {
		body string
		want titlesAsk
	}{
		{`{"query":"Duna","year":1984,"kind":"movie"}`, titlesAsk{"Duna", 1984, "movie"}},
		{`{"query":"  1917 "}`, titlesAsk{"1917", 0, ""}},
		{`{"query":"Blade Runner 2049","kind":"tv"}`, titlesAsk{"Blade Runner 2049", 0, "tv"}},
		{`{"query":"` + longest + `"}`, titlesAsk{longest, 0, ""}},
	} {
		w := titlesCall(r, http.MethodPost, routeTitles, tok, good.body)
		var got []tmdb.Match
		if w.Code != http.StatusOK || json.Unmarshal(w.Body.Bytes(), &got) != nil || len(got) != 1 || got[0].Title != good.want.title {
			t.Fatalf("%s: got %d %s", good.body, w.Code, w.Body)
		}
	}
	if want := []titlesAsk{{"Duna", 1984, "movie"}, {"1917", 0, ""}, {"Blade Runner 2049", 0, "tv"}, {longest, 0, ""}}; !reflect.DeepEqual(asked, want) {
		t.Fatalf("asked %+v, want %+v", asked, want)
	}
}

func TestTmdbTitlesBodyCapAndAuth(t *testing.T) {
	search := func(context.Context, string, int, string) ([]tmdb.Match, error) { return nil, nil }
	imdb := func(context.Context, string, int) (string, error) { return "", nil }
	r, tm := titlesRouter(t, search, imdb)
	tok := titlesUser(t, tm, 7, auth.RoleUser)
	big := `{"query":"` + strings.Repeat("a", MaxTmdbTitlesBody) + `"}`
	trailingSpaces := `{"query":"Duna"}` + strings.Repeat(" ", MaxTmdbTitlesBody)
	for _, tc := range []struct {
		name   string
		body   string
		length int64
	}{
		{"declared too large", big, int64(len(big))},
		{"unknown length too large", big, -1},
		{"unknown length trailing spaces", trailingSpaces, -1},
	} {
		req := httptest.NewRequest(http.MethodPost, routeTitles, strings.NewReader(tc.body))
		req.Header.Set("Authorization", "Bearer "+tok)
		req.ContentLength = tc.length
		w := httptest.NewRecorder()
		r.ServeHTTP(w, req)
		if w.Code != http.StatusRequestEntityTooLarge {
			t.Fatalf("%s: got %d %s, want 413", tc.name, w.Code, w.Body)
		}
	}
	for _, bad := range []string{`{"query":"Duna"}{"query":"other"}`, `{"query":"Duna"} garbage`} {
		if w := titlesCall(r, http.MethodPost, routeTitles, tok, bad); w.Code != http.StatusBadRequest {
			t.Fatalf("trailing %q: got %d %s, want 400", bad, w.Code, w.Body)
		}
	}
	body := `{"query":"Duna"}`
	if w := titlesCall(r, http.MethodPost, routeTitles, "", body); w.Code != http.StatusUnauthorized {
		t.Fatalf("without a token got %d, want 401", w.Code)
	}
	guest := titlesUser(t, tm, 8, auth.RoleGuest)
	if w := titlesCall(r, http.MethodPost, routeTitles, guest, body); w.Code != http.StatusForbidden {
		t.Fatalf("a guest posting got %d, want 403", w.Code)
	}
	if w := titlesCall(r, http.MethodGet, "/api/tmdb/titles/movie/1/imdb", guest, ""); w.Code != http.StatusOK {
		t.Fatalf("a guest reading got %d %s, want 200", w.Code, w.Body)
	}
}

func TestTmdbTitlesErrors(t *testing.T) {
	var failure error
	search := func(context.Context, string, int, string) ([]tmdb.Match, error) { return nil, failure }
	r, tm := titlesRouter(t, search, nil)
	tok := titlesUser(t, tm, 7, auth.RoleUser)
	body := `{"query":"Duna"}`

	failure = tmdb.ErrDisabled
	if w := titlesCall(r, http.MethodPost, routeTitles, tok, body); w.Code != http.StatusServiceUnavailable || !strings.Contains(w.Body.String(), ErrTMDBDisabled) {
		t.Fatalf("no key got %d %s, want 503", w.Code, w.Body)
	}
	failure = errors.New(`Get "https://api.themoviedb.org/3/search/multi?query=Duna": EOF`)
	w := titlesCall(r, http.MethodPost, routeTitles, tok, body)
	if w.Code != http.StatusBadGateway || strings.Contains(w.Body.String(), "Duna") || strings.Contains(w.Body.String(), "EOF") {
		t.Fatalf("upstream failure got %d %s, want 502 without the upstream text", w.Code, w.Body)
	}
}

func TestTmdbTitlesCancelsInFlightLookupAndReleasesSlot(t *testing.T) {
	slowStarted := make(chan struct{})
	slowCanceled := make(chan struct{})
	holdStarted := make(chan struct{})
	releaseHold := make(chan struct{})
	search := func(ctx context.Context, query string, _ int, _ string) ([]tmdb.Match, error) {
		switch query {
		case "slow":
			close(slowStarted)
			<-ctx.Done()
			close(slowCanceled)
			return nil, ctx.Err()
		case "hold":
			close(holdStarted)
			<-releaseHold
			return []tmdb.Match{}, nil
		default:
			return []tmdb.Match{}, nil
		}
	}
	r, tm := titlesRouter(t, search, nil)
	tok := titlesUser(t, tm, 7, auth.RoleUser)

	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	doneSlow := make(chan int, 1)
	go func() {
		req := httptest.NewRequest(http.MethodPost, routeTitles, strings.NewReader(`{"query":"slow"}`)).WithContext(ctx)
		req.Header.Set("Authorization", "Bearer "+tok)
		w := httptest.NewRecorder()
		r.ServeHTTP(w, req)
		doneSlow <- w.Code
	}()
	doneHold := make(chan int, 1)
	go func() {
		doneHold <- titlesCall(r, http.MethodPost, routeTitles, tok, `{"query":"hold"}`).Code
	}()

	<-slowStarted
	<-holdStarted
	if w := titlesCall(r, http.MethodPost, routeTitles, tok, `{"query":"fast"}`); w.Code != http.StatusTooManyRequests {
		t.Fatalf("while both slots are busy got %d, want 429", w.Code)
	}

	cancel()
	select {
	case <-slowCanceled:
	case <-time.After(2 * time.Second):
		t.Fatal("canceling the HTTP request did not cancel the in-flight lookup")
	}
	if code := <-doneSlow; code != httpshared.StatusClientClosedRequest {
		t.Fatalf("canceled lookup got %d, want 499", code)
	}

	// The freed slot must be usable immediately while the other lookup is still running.
	if w := titlesCall(r, http.MethodPost, routeTitles, tok, `{"query":"fast"}`); w.Code != http.StatusOK {
		t.Fatalf("after cancel got %d %s, want 200", w.Code, w.Body)
	}
	close(releaseHold)
	if code := <-doneHold; code != http.StatusOK {
		t.Fatalf("hold lookup got %d, want 200", code)
	}
}

func TestTmdbTitlesBudget(t *testing.T) {
	var deadline time.Time
	search := func(ctx context.Context, _ string, _ int, _ string) ([]tmdb.Match, error) {
		deadline, _ = ctx.Deadline()
		return nil, nil
	}
	r, tm := titlesRouter(t, search, nil)
	tok := titlesUser(t, tm, 7, auth.RoleUser)
	post := func(tok, body string) *httptest.ResponseRecorder {
		return titlesCall(r, http.MethodPost, routeTitles, tok, body)
	}
	if w := post(tok, `{"query":"Duna"}`); w.Code != http.StatusOK {
		t.Fatalf("first got %d %s", w.Code, w.Body)
	}
	if left := time.Until(deadline); left <= 0 || left > titlesBudget {
		t.Fatalf("one lookup must be bounded by %v, got %v", titlesBudget, left)
	}
	for i := 1; i < 30; i++ {
		if w := post(tok, `{"query":"x"}`); w.Code != http.StatusOK {
			t.Fatalf("call %d of the minute got %d", i+1, w.Code)
		}
	}
	w := post(tok, `{"query":"x"}`)
	if w.Code != http.StatusTooManyRequests || w.Header().Get("Retry-After") == "" {
		t.Fatalf("the 31st call got %d %s, want 429 with Retry-After", w.Code, w.Body)
	}
	if w := post(titlesUser(t, tm, 8, auth.RoleUser), `{"query":"x"}`); w.Code != http.StatusOK {
		t.Fatalf("another user's budget got %d", w.Code)
	}
}

func TestTmdbTitlesTwoAtATimeShareTheBudgetWithImdb(t *testing.T) {
	started := make(chan struct{}, 2)
	gate := make(chan struct{})
	search := func(context.Context, string, int, string) ([]tmdb.Match, error) {
		started <- struct{}{}
		<-gate
		return nil, nil
	}
	imdb := func(context.Context, string, int) (string, error) { return "tt1", nil }
	r, tm := titlesRouter(t, search, imdb)
	tok := titlesUser(t, tm, 7, auth.RoleUser)

	var wg sync.WaitGroup
	for i := 0; i < 2; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			titlesCall(r, http.MethodPost, routeTitles, tok, `{"query":"x"}`)
		}()
	}
	<-started
	<-started
	w := titlesCall(r, http.MethodPost, routeTitles, tok, `{"query":"y"}`)
	if w.Code != http.StatusTooManyRequests || w.Header().Get("Retry-After") == "" {
		t.Fatalf("the third concurrent call got %d, want 429 with Retry-After", w.Code)
	}
	if w := titlesCall(r, http.MethodGet, "/api/tmdb/titles/movie/1/imdb", tok, ""); w.Code != http.StatusTooManyRequests {
		t.Fatalf("imdb shares the budget: got %d, want 429", w.Code)
	}
	close(gate)
	wg.Wait()
	if w := titlesCall(r, http.MethodGet, "/api/tmdb/titles/movie/1/imdb", tok, ""); w.Code != http.StatusOK {
		t.Fatalf("after the calls ended got %d, want 200", w.Code)
	}
}

func TestTmdbImdbID(t *testing.T) {
	var asked []string
	var behaviour func(kind string, id int) (string, error)
	imdb := func(_ context.Context, kind string, id int) (string, error) {
		asked = append(asked, kind)
		return behaviour(kind, id)
	}
	r, tm := titlesRouter(t, nil, imdb)
	tok := titlesUser(t, tm, 7, auth.RoleUser)
	get := func(path, tok string) *httptest.ResponseRecorder {
		return titlesCall(r, http.MethodGet, path, tok, "")
	}
	for _, bad := range []string{"/api/tmdb/titles/film/1/imdb", "/api/tmdb/titles/movie/0/imdb", "/api/tmdb/titles/movie/x/imdb", "/api/tmdb/titles/movie/-1/imdb"} {
		if w := get(bad, tok); w.Code != http.StatusBadRequest {
			t.Errorf("%s: got %d %s, want 400", bad, w.Code, w.Body)
		}
	}
	if len(asked) != 0 {
		t.Fatalf("a bad path reached the catalog: %v", asked)
	}

	behaviour = func(string, int) (string, error) { return "tt0083658", nil }
	if w := get("/api/tmdb/titles/movie/15121/imdb", tok); w.Code != http.StatusOK || strings.TrimSpace(w.Body.String()) != `{"imdbId":"tt0083658"}` {
		t.Fatalf("got %d %s", w.Code, w.Body)
	}
	behaviour = func(string, int) (string, error) { return "", nil }
	if w := get("/api/tmdb/titles/tv/1399/imdb", tok); w.Code != http.StatusOK || strings.TrimSpace(w.Body.String()) != `{"imdbId":""}` {
		t.Fatalf("no id got %d %s, want an empty imdbId", w.Code, w.Body)
	}
	behaviour = func(string, int) (string, error) {
		return "", errors.New(`Get "https://api.themoviedb.org/3/tv/1/external_ids?api_key=k": EOF`)
	}
	if w := get("/api/tmdb/titles/tv/1/imdb", tok); w.Code != http.StatusBadGateway || strings.Contains(w.Body.String(), "external_ids") {
		t.Fatalf("upstream failure got %d %s, want 502 without the upstream text", w.Code, w.Body)
	}
	behaviour = func(string, int) (string, error) { return "", tmdb.ErrDisabled }
	if w := get("/api/tmdb/titles/tv/1/imdb", tok); w.Code != http.StatusServiceUnavailable {
		t.Fatalf("no key got %d, want 503", w.Code)
	}
	if want := []string{"movie", "tv", "tv", "tv"}; !reflect.DeepEqual(asked, want) {
		t.Fatalf("asked %v, want %v", asked, want)
	}
}
