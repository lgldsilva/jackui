package ai

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/lgldsilva/jackui/internal/config"
)

func freeClientForSlots(slots ...Slot) *Client {
	return &Client{
		slots:     slots,
		providers: map[string]config.AIProvider{},
		breaker:   newBreaker(),
		http:      &http.Client{Timeout: 5 * time.Second},
	}
}

func TestInterpretActionsAndProse(t *testing.T) {
	now := time.Now().Year()
	cases := []struct {
		name       string
		reply      string
		wantAction string
		wantTitle  string
		wantLen    int
	}{
		{
			name:       "library",
			reply:      `{"action":"library","title":"Duna 2","aliases":["Dune Part Two"],"year":2024,"kind":"movie"}`,
			wantAction: "library",
			wantTitle:  "Duna 2",
		},
		{
			name:       "search_with_prose_and_fence",
			reply:      "Here is the JSON:\n```json\n{\"action\":\"search\",\"title\":\"Ruptura\",\"year\":2022,\"kind\":\"tv\",\"season\":2,\"episode\":0,\"resolution\":\"1080p\",\"audio\":\"dubbed\"}\n```\nDone.",
			wantAction: "search",
			wantTitle:  "Ruptura",
		},
		{
			name:       "suggest",
			reply:      `{"action":"suggest","suggestions":[{"title":"Blade Runner","year":1982,"kind":"movie"},{"title":"Aliens","year":1986,"kind":"movie"}]}`,
			wantAction: "suggest",
			wantLen:    2,
		},
		{
			name:       "unknown",
			reply:      `{"action":"unknown","title":"should be cleared","aliases":["noise"]}`,
			wantAction: "unknown",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			srv := httptest.NewServer(jsonChat(tc.reply, http.StatusOK))
			defer srv.Close()

			c := freeClientForSlots(Slot{ID: "groq:m", Provider: "groq", Model: "m", BaseURL: srv.URL, Free: true})
			got, err := c.Interpret(context.Background(), "pedido", nil)
			if err != nil {
				t.Fatalf("Interpret: %v", err)
			}
			if got.Action != tc.wantAction || got.Title != tc.wantTitle || len(got.Suggestions) != tc.wantLen {
				t.Fatalf("got %+v, want action=%q title=%q suggestions=%d", got, tc.wantAction, tc.wantTitle, tc.wantLen)
			}
			if got.Action == "unknown" && len(got.Aliases) != 0 {
				t.Fatalf("unknown must clear aliases, got %+v", got)
			}
			if got.Year > now+maxInterpretYearAhead {
				t.Fatalf("unexpected year %d", got.Year)
			}
		})
	}
}

func TestInterpretContinuationSendsPreviousWithoutAliasesOrSuggestions(t *testing.T) {
	var seenUser string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req chatReq
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			t.Errorf("decode req: %v", err)
		}
		if len(req.Messages) == 2 {
			seenUser = req.Messages[1].Content
		}
		jsonChat(`{"action":"search","title":"Duna 2","year":2024,"kind":"movie","resolution":"2160p"}`, http.StatusOK)(w, r)
	}))
	defer srv.Close()

	prev := &ChatPrevious{Action: "search", Title: "Duna 2", Year: 2024, Kind: "movie", Resolution: "1080p"}
	c := freeClientForSlots(Slot{ID: "groq:m", Provider: "groq", Model: "m", BaseURL: srv.URL, Free: true})
	got, err := c.Interpret(context.Background(), "e em 4K?", prev)
	if err != nil {
		t.Fatalf("Interpret: %v", err)
	}
	if got.Resolution != "2160p" || got.Title != "Duna 2" {
		t.Fatalf("unexpected continuation result: %+v", got)
	}
	if strings.Contains(seenUser, "aliases") || strings.Contains(seenUser, "suggestions") {
		t.Fatalf("previous leaked aliases/suggestions into prompt: %s", seenUser)
	}
	if !strings.Contains(seenUser, "Duna 2") || !strings.Contains(seenUser, "e em 4K?") {
		t.Fatalf("prompt missing message or previous title: %s", seenUser)
	}
}

func TestInterpretNormalizationBounds(t *testing.T) {
	now := time.Now().Year()
	overTitle := strings.Repeat("a", maxInterpretTitleRunes+1)
	overAlias := strings.Repeat("b", maxInterpretAliasRunes+1)

	got, ok := parseInterpretJSON(`{
		"action":"suggest",
		"title":"`+overTitle+`",
		"aliases":["A\u0000\nB","a b","`+overAlias+`","Alias 2","Alias 3","Alias 4"],
		"year":1800,
		"kind":"documentary",
		"season":1000,
		"episode":-3,
		"resolution":"4k",
		"audio":"stereo",
		"suggestions":[
			{"title":"  S1\t\u0000One  ","year":`+itoa(now+6)+`,"kind":"other"},
			{"title":"","year":2020,"kind":"movie"},
			{"title":"S2","year":1999,"kind":"movie"},
			{"title":"S3","year":2000,"kind":"tv"},
			{"title":"S4","year":2001,"kind":"movie"},
			{"title":"S5","year":2002,"kind":"movie"},
			{"title":"S6","year":2003,"kind":"movie"},
			{"title":"S7","year":2004,"kind":"movie"}
		]
	}`, now)
	if !ok {
		t.Fatal("expected valid suggest intent")
	}
	if got.Title != "" || got.Year != 0 || got.Kind != "unknown" || got.Season != 0 || got.Episode != 0 || got.Resolution != "" || got.Audio != "" {
		t.Fatalf("invalid optional fields not cleared: %+v", got)
	}
	if len(got.Aliases) != 3 || got.Aliases[0] != "A B" {
		t.Fatalf("bad aliases normalization: %+v", got.Aliases)
	}
	if len(got.Suggestions) != 6 || got.Suggestions[0].Title != "S1 One" || got.Suggestions[0].Year != 0 || got.Suggestions[0].Kind != "unknown" {
		t.Fatalf("bad suggestions normalization: %+v", got.Suggestions)
	}

	if res, ok := parseInterpretJSON(`{"action":"library","title":""}`, now); !ok || res.Action != "unknown" {
		t.Fatalf("library without title should become unknown, got %+v ok=%v", res, ok)
	}
	if res, ok := parseInterpretJSON(`{"action":"search","title":"   "}`, now); !ok || res.Action != "unknown" {
		t.Fatalf("search without title should become unknown, got %+v ok=%v", res, ok)
	}
	if res, ok := parseInterpretJSON(`{"action":"suggest","suggestions":[{"title":""}]}`, now); !ok || res.Action != "unknown" {
		t.Fatalf("suggest without valid suggestion should become unknown, got %+v ok=%v", res, ok)
	}
	if _, ok := parseInterpretJSON(`{"action":"delete","title":"x"}`, now); ok {
		t.Fatal("invented action must fail parsing")
	}
	if _, ok := parseInterpretJSON(`plain prose without json`, now); ok {
		t.Fatal("prose without JSON must fail parsing")
	}
	if _, ok := parseInterpretJSON(`{invalid json}`, now); ok {
		t.Fatal("broken JSON must fail parsing")
	}
}

func TestNormalizePrevious(t *testing.T) {
	now := time.Now().Year()
	if got, ok := NormalizePrevious(nil, now); !ok || got != (ChatPrevious{}) {
		t.Fatalf("nil previous = %+v ok=%v", got, ok)
	}
	if _, ok := NormalizePrevious(&ChatPrevious{Action: "invented"}, now); ok {
		t.Fatal("invalid action should fail NormalizePrevious")
	}
	got, ok := NormalizePrevious(&ChatPrevious{Action: "search", Title: "", Year: 2024}, now)
	if !ok || got.Action != "unknown" || got.Year != 0 {
		t.Fatalf("search without title should normalize to unknown: %+v ok=%v", got, ok)
	}
	got, ok = NormalizePrevious(&ChatPrevious{Action: "SEARCH", Title: "Duna\t2", Year: 2024, Kind: "movie", Season: 2, Episode: 1000, Resolution: "1080P", Audio: "DUAL"}, now)
	if !ok || got.Action != "search" || got.Title != "Duna 2" || got.Episode != 0 || got.Resolution != "1080p" || got.Audio != "dual" {
		t.Fatalf("unexpected normalized previous: %+v ok=%v", got, ok)
	}
}

func TestInterpretSlotFallbackAndUnknownStops(t *testing.T) {
	var firstCalls, secondCalls int32
	bad := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		atomic.AddInt32(&firstCalls, 1)
		jsonChat(`{"action":"invented","title":"x"}`, http.StatusOK)(w, r)
	}))
	defer bad.Close()
	unknown := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		atomic.AddInt32(&secondCalls, 1)
		jsonChat(`{"action":"unknown"}`, http.StatusOK)(w, r)
	}))
	defer unknown.Close()
	never := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		t.Error("slot after valid unknown must not be called")
		jsonChat(`{"action":"library","title":"X"}`, http.StatusOK)(w, r)
	}))
	defer never.Close()

	c := freeClientForSlots(
		Slot{ID: "groq:1", Provider: "groq", Model: "1", BaseURL: bad.URL, Free: true},
		Slot{ID: "groq:2", Provider: "groq", Model: "2", BaseURL: unknown.URL, Free: true},
		Slot{ID: "groq:3", Provider: "groq", Model: "3", BaseURL: never.URL, Free: true},
	)
	got, err := c.Interpret(context.Background(), "olá", nil)
	if err != nil {
		t.Fatalf("Interpret: %v", err)
	}
	if got.Action != "unknown" {
		t.Fatalf("got %+v, want unknown", got)
	}
	if atomic.LoadInt32(&firstCalls) != 1 || atomic.LoadInt32(&secondCalls) != 1 {
		t.Fatalf("unexpected call counts: first=%d second=%d", firstCalls, secondCalls)
	}
}

func TestInterpretAllInvalidReturnsError(t *testing.T) {
	srv := httptest.NewServer(jsonChat(`not json at all`, http.StatusOK))
	defer srv.Close()

	c := freeClientForSlots(Slot{ID: "groq:m", Provider: "groq", Model: "m", BaseURL: srv.URL, Free: true})
	if got, err := c.Interpret(context.Background(), "duna", nil); !errors.Is(err, ErrInterpretInvalid) || got != nil {
		t.Fatalf("got (%+v, %v), want (nil, ErrInterpretInvalid)", got, err)
	}
}

func TestInterpretNeverCallsPaidOrUnknownCostSlots(t *testing.T) {
	var paidCalled int32
	paid := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		atomic.AddInt32(&paidCalled, 1)
		jsonChat(`{"action":"library","title":"Duna"}`, http.StatusOK)(w, r)
	}))
	defer paid.Close()

	c := freeClientForSlots(
		Slot{ID: "openrouter:paid", Provider: "openrouter", Model: "paid", BaseURL: paid.URL, Free: false, CostPer1M: 1.5},
		Slot{ID: "opencode:unknown", Provider: "opencode", Model: "x", BaseURL: paid.URL, Free: false, CostPer1M: -1},
	)
	if _, err := c.Interpret(context.Background(), "duna", nil); !errors.Is(err, ErrNoFreeSlot) {
		t.Fatalf("err = %v, want ErrNoFreeSlot", err)
	}
	if atomic.LoadInt32(&paidCalled) != 0 {
		t.Fatalf("paid/unknown slot called %d times", paidCalled)
	}

	var nilClient *Client
	if nilClient.Slots() != nil {
		t.Fatal("nil client Slots() must return nil")
	}
	if _, err := nilClient.Interpret(context.Background(), "duna", nil); !errors.Is(err, ErrNoFreeSlot) {
		t.Fatalf("nil client err = %v, want ErrNoFreeSlot", err)
	}
}

func TestInterpretDeadlineAndCancelDoNotTripBreaker(t *testing.T) {
	release := make(chan struct{})
	slow := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		select {
		case <-r.Context().Done():
		case <-release:
		}
	}))
	defer slow.Close()
	defer close(release)

	c := freeClientForSlots(Slot{ID: "groq:slow", Provider: "groq", Model: "slow", BaseURL: slow.URL, Free: true})
	for i := 0; i < 2; i++ {
		ctx, cancel := context.WithTimeout(context.Background(), 40*time.Millisecond)
		_, err := c.Interpret(ctx, "duna", nil)
		cancel()
		if !errors.Is(err, context.DeadlineExceeded) {
			t.Fatalf("attempt %d: err = %v, want context.DeadlineExceeded", i, err)
		}
	}
	if !c.breaker.available("groq", "groq:slow") {
		t.Fatal("two cancellations/timeouts must not open the shared circuit breaker")
	}
	if c.breaker.slot["groq:slow"] != nil {
		t.Fatalf("cancellation recorded failure on slot: %+v", c.breaker.slot["groq:slow"])
	}
}

func TestInterpretManyCancellationsDoNotAccumulateWait(t *testing.T) {
	var calls atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = io.Copy(io.Discard, r.Body) // else the server misses the disconnect
		if calls.Add(1) == 1 {             // the cancelled chat message
			<-r.Context().Done()
			return
		}
		jsonChat(`{"title":"Duna","year":2021,"kind":"movie"}`, http.StatusOK)(w, r)
	}))
	defer srv.Close()

	c := freeClientForSlots(Slot{ID: "google:m", Provider: "google", Model: "m", BaseURL: srv.URL, Free: true})
	c.limiter = newProviderLimiter(map[string]int{"google": 300}) // 200ms interval

	// First call claims the single slot and times out; subsequent calls must fail
	// fast with ErrInterpretBusy without pushing nextFree further into the future.
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Millisecond)
	_, _ = c.Interpret(ctx, "primeira", nil)
	cancel()

	for i := 0; i < 30; i++ {
		start := time.Now()
		_, err := c.Interpret(context.Background(), "rajada", nil)
		if !errors.Is(err, ErrInterpretBusy) {
			t.Fatalf("call %d: err = %v, want ErrInterpretBusy", i, err)
		}
		if d := time.Since(start); d > 40*time.Millisecond {
			t.Fatalf("call %d waited %v, expected immediate busy", i, d)
		}
	}

	// An ordinary AI call immediately after must wait at most one interval (~200ms),
	// never 30 * 200ms.
	start := time.Now()
	if res, _, err := c.IdentifyTitle(context.Background(), "Duna.2021.mkv"); err != nil || res == nil || res.Title != "Duna" {
		t.Fatalf("IdentifyTitle: %+v, %v", res, err)
	}
	if d := time.Since(start); d > 350*time.Millisecond {
		t.Fatalf("normal AI call waited %v after cancelled chat burst", d)
	}
}

func TestInterpretBusyFallsThroughToFreeSlot(t *testing.T) {
	var backupCalls int32
	backup := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		atomic.AddInt32(&backupCalls, 1)
		jsonChat(`{"action":"library","title":"Duna"}`, http.StatusOK)(w, r)
	}))
	defer backup.Close()

	c := freeClientForSlots(
		Slot{ID: "google:m", Provider: "google", Model: "m", BaseURL: "http://127.0.0.1:1", Free: true},
		Slot{ID: "groq:m", Provider: "groq", Model: "m", BaseURL: backup.URL, Free: true},
	)
	c.limiter = newProviderLimiter(map[string]int{"google": 1})
	if !c.limiter.tryReserve("google") {
		t.Fatal("first tryReserve should succeed")
	}
	got, err := c.Interpret(context.Background(), "tenho Duna?", nil)
	if err != nil {
		t.Fatalf("Interpret: %v", err)
	}
	if got.Title != "Duna" || atomic.LoadInt32(&backupCalls) != 1 {
		t.Fatalf("got %+v backupCalls=%d", got, backupCalls)
	}
}

func TestInterpretRedactsProviderErrorBodyAndDoesNotHeal(t *testing.T) {
	sentinel := "SECRET_USER_MESSAGE_XYZ_999"
	errSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusNotFound)
		_, _ = w.Write([]byte(`{"error":{"message":"model_not_found echoing ` + sentinel + `"}}`))
	}))
	defer errSrv.Close()

	c := freeClientForSlots(Slot{ID: "groq:dead", Provider: "groq", Model: "dead", BaseURL: errSrv.URL, Free: true})
	_, err := c.Interpret(context.Background(), sentinel, nil)
	if !errors.Is(err, ErrInterpretUnavailable) {
		t.Fatalf("err = %v, want ErrInterpretUnavailable", err)
	}
	if strings.Contains(err.Error(), sentinel) {
		t.Fatalf("Interpret leaked sentinel in error: %v", err)
	}
	if _, healing := c.healing.Load("groq"); healing {
		t.Fatal("Interpret must not trigger healProvider")
	}
	// The next ordinary caller must still reach the slot: it is what heals it.
	_, _ = c.Interpret(context.Background(), sentinel, nil)
	if !c.breaker.available("groq", "groq:dead") {
		t.Fatal("a missing model closed the slot to the callers that heal it")
	}
}

type roundTrip func(*http.Request) (*http.Response, error)

func (f roundTrip) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

func TestInterpretSetsItsOwnDeadline(t *testing.T) {
	c := freeClientForSlots(Slot{ID: "groq:m", Provider: "groq", Model: "m", BaseURL: "http://ai.test", Free: true})
	var left time.Duration
	c.http = &http.Client{Transport: roundTrip(func(r *http.Request) (*http.Response, error) {
		if at, ok := r.Context().Deadline(); ok {
			left = time.Until(at)
		}
		return nil, errors.New("offline")
	})}
	_, _ = c.Interpret(context.Background(), "duna", nil)
	if left <= InterpretTimeout-5*time.Second || left > InterpretTimeout {
		t.Fatalf("deadline in %v, want about %v", left, InterpretTimeout)
	}
}

func TestInterpretRateLimitParksProvider(t *testing.T) {
	rlSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Retry-After", "60")
		w.WriteHeader(http.StatusTooManyRequests)
	}))
	defer rlSrv.Close()

	c := freeClientForSlots(Slot{ID: "groq:m", Provider: "groq", Model: "m", BaseURL: rlSrv.URL, Free: true})
	if _, err := c.Interpret(context.Background(), "duna", nil); !errors.Is(err, ErrInterpretUnavailable) {
		t.Fatalf("err = %v, want ErrInterpretUnavailable", err)
	}
	if c.breaker.available("groq", "groq:m") {
		t.Fatal("429 should park provider on breaker")
	}
	// Second call while breaker is open still returns ErrInterpretUnavailable (503, not 404).
	if _, err := c.Interpret(context.Background(), "duna", nil); !errors.Is(err, ErrInterpretUnavailable) {
		t.Fatalf("open breaker err = %v, want ErrInterpretUnavailable", err)
	}
}

func TestTryReserveNilAndUnthrottled(t *testing.T) {
	var nilLimiter *providerLimiter
	if !nilLimiter.tryReserve("google") {
		t.Fatal("nil limiter tryReserve must succeed")
	}
	l := newProviderLimiter(map[string]int{"google": 60})
	if !l.tryReserve("groq") {
		t.Fatal("unthrottled provider tryReserve must succeed")
	}
}

func itoa(n int) string {
	b, _ := json.Marshal(n)
	return string(b)
}

// Free models often quote numbers or get one optional field wrong; only that
// field may be lost.
func TestParseInterpretKeepsTheRestOfAMalformedAnswer(t *testing.T) {
	got, ok := parseInterpretJSON(`{"action":"search","title":"Ruptura","aliases":"Severance","year":"2022","kind":7,
		"season":"2","episode":1.5,"resolution":null,"audio":["dual"],"suggestions":{}}`, 2026)
	if !ok || got.Action != "search" || got.Title != "Ruptura" || got.Year != 2022 || got.Season != 2 ||
		got.Episode != 0 || got.Kind != "unknown" || got.Audio != "" || len(got.Aliases) != 0 {
		t.Fatalf("got %+v ok=%v", got, ok)
	}
	got, ok = parseInterpretJSON(`{"action":"suggest","suggestions":[{"title":"Blade Runner","year":"1982"},"x",{"title":"Akira","year":1988}]}`, 2026)
	if !ok || len(got.Suggestions) != 2 || got.Suggestions[0].Year != 1982 || got.Suggestions[1].Title != "Akira" {
		t.Fatalf("got %+v ok=%v", got, ok)
	}
	if _, ok := parseInterpretJSON(`{"action":3,"title":"x"}`, 2026); ok {
		t.Fatal("an answer without a valid action was accepted")
	}
}
