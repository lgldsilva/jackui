package ai

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/lgldsilva/jackui/internal/config"
)

// fakeAI answers every request with one reply, or only with a status.
type fakeAI struct {
	*httptest.Server
	calls atomic.Int32
}

func newFakeAI(t *testing.T, status int, reply string) *fakeAI {
	t.Helper()
	f := &fakeAI{}
	f.Server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		f.calls.Add(1)
		w.WriteHeader(status)
		_, _ = io.WriteString(w, `{"choices":[{"message":{"content":"`+strings.ReplaceAll(reply, `"`, `\"`)+`"}}]}`)
	}))
	t.Cleanup(f.Close)
	return f
}

func titlesOf(own, chain *fakeAI) *Client {
	cfg := config.AIConfig{Enabled: true}
	if chain != nil {
		cfg.Providers = map[string]config.AIProvider{"ollama": {BaseURL: chain.URL}}
		cfg.Chain = []config.AIChainSlot{{ID: "chain", Provider: "ollama", Model: "m"}}
	}
	c := NewTitles(cfg, config.ChatAIConfig{BaseURL: own.URL, Model: "glm"})
	c.own.limiter = nil // the pace has its own test
	return c
}

func TestTitlesAskTheOwnProviderFirst(t *testing.T) {
	ctx := context.Background()
	for name, use := range map[string]struct {
		reply string
		ask   func(*Client) bool
	}{
		"identify": {`{"title":"Duna","year":2021}`, func(c *Client) bool {
			r, slot, err := c.IdentifyTitle(ctx, "x")
			return err == nil && r.Title == "Duna" && slot != ""
		}},
		"rename": {`{"title":"Duna","year":2021,"kind":"movie"}`, func(c *Client) bool {
			r, slot, err := c.ExtractRenameMetadata(ctx, "x")
			return err == nil && r.Title == "Duna" && slot != ""
		}},
		"music":    {`Duna`, func(c *Client) bool { return c.MusicQuery(ctx, "x") == "Duna" }},
		"schedule": {`{"kind":"daily","hour":9}`, func(c *Client) bool { r, err := c.ParseSchedule(ctx, "x"); return err == nil && r.Hour == 9 }},
	} {
		t.Run(name, func(t *testing.T) {
			own, chain := newFakeAI(t, 200, use.reply), newFakeAI(t, 200, use.reply)
			if !use.ask(titlesOf(own, chain)) || own.calls.Load() != 1 || chain.calls.Load() != 0 {
				t.Fatalf("own asked %d times, chain %d", own.calls.Load(), chain.calls.Load())
			}
			if !use.ask(titlesOf(own, nil)) {
				t.Fatal("the own provider must do without a chain")
			}
			down := newFakeAI(t, http.StatusBadGateway, "")
			c := titlesOf(down, chain)
			for range 3 {
				if !use.ask(c) {
					t.Fatal("the chain must answer when the own provider fails")
				}
			}
			if down.calls.Load() != breakerFailureThreshold || chain.calls.Load() != 3 {
				t.Fatalf("a failing provider was asked %d times, chain %d", down.calls.Load(), chain.calls.Load())
			}
		})
	}
}

func TestTitlesKeepTheOwnProviderOutOfTheChain(t *testing.T) {
	own := newFakeAI(t, 200, "")
	c := titlesOf(own, own)
	c.AdoptBenchmark([]SlotScore{{SlotID: "best", Provider: "ollama", Model: "n", Samples: 1}})
	if s := c.Slots(); len(s) != 1 || s[0].ID != "best" {
		t.Fatalf("chain = %+v", s)
	}
	if s := c.TitleSlots(); len(s) != 2 || s[0].Provider != chatProvider || s[1].ID != "best" {
		t.Fatalf("titles ask %+v", s)
	}
	if (*Client)(nil).TitleSlots() != nil {
		t.Fatal("no client, nothing to ask")
	}
}

func TestNewTitlesWithoutUsableProvider(t *testing.T) {
	good := config.ChatAIConfig{BaseURL: "http://bridge/v1", Model: "m"}
	if NewTitles(config.AIConfig{}, good) != nil {
		t.Fatal("AI turned off must stay off")
	}
	for _, own := range []config.ChatAIConfig{{}, {Model: "m"}} {
		if NewTitles(config.AIConfig{Enabled: true}, own) != nil {
			t.Fatalf("%+v: nothing to ask", own)
		}
	}
}

// A page of new cards queues its titles. Those that waited too long must not put a
// provider that works aside, nor take the turns of the ones that come after.
func TestTitlesWaitingForTheirTurnDoNotBlameTheProvider(t *testing.T) {
	own := newFakeAI(t, 200, `{"title":"Duna"}`)
	c := titlesOf(own, nil)
	c.own.limiter = newProviderLimiter(map[string]int{chatProvider: 600})
	turn := time.Now().Add(300 * time.Millisecond)
	c.own.limiter.nextFree[chatProvider] = turn
	for range breakerFailureThreshold + 1 {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Millisecond)
		if _, _, err := c.IdentifyTitle(ctx, "x"); err == nil {
			t.Fatal("answered before its turn")
		}
		cancel()
	}
	if got := c.own.limiter.nextFree[chatProvider]; !got.Equal(turn) {
		t.Fatalf("turns nobody used moved the next one by %v", got.Sub(turn))
	}
	if r, _, err := c.IdentifyTitle(context.Background(), "x"); err != nil || r.Title != "Duna" {
		t.Fatalf("r=%+v err=%v", r, err)
	}
}

// Waiting longer than the provider's own limit is still not its fault.
func TestTitlesWaitIsNotPartOfTheProvidersTime(t *testing.T) {
	own := newFakeAI(t, 200, `{"title":"Duna"}`)
	c := titlesOf(own, nil)
	c.own.limiter = newProviderLimiter(map[string]int{chatProvider: 600})
	c.own.limiter.nextFree[chatProvider] = time.Now().Add(150 * time.Millisecond)
	old := ownTitleTimeout
	ownTitleTimeout = 100 * time.Millisecond
	defer func() { ownTitleTimeout = old }()
	if r, _, err := c.IdentifyTitle(context.Background(), "x"); err != nil || r.Title != "Duna" {
		t.Fatalf("r=%+v err=%v", r, err)
	}
}

func TestTitlesStopAskingForAModelThatIsGone(t *testing.T) {
	gone := newFakeAI(t, http.StatusNotFound, "")
	c := titlesOf(gone, nil)
	for range breakerFailureThreshold + 3 {
		_, _, _ = c.IdentifyTitle(context.Background(), "x")
	}
	if n := gone.calls.Load(); n != breakerFailureThreshold {
		t.Fatalf("asked %d times", n)
	}
}

func TestTitlesPaceTheOwnProvider(t *testing.T) {
	c := NewTitles(config.AIConfig{Enabled: true}, config.ChatAIConfig{BaseURL: "http://bridge/v1", Model: "m"})
	if got := c.own.limiter.intervals[chatProvider]; got != time.Second {
		t.Fatalf("interval = %v", got)
	}
}

// slowAI never finishes its answer; halfway, it stops after the headers.
func slowAI(t *testing.T, halfway bool) *fakeAI {
	t.Helper()
	f := &fakeAI{}
	f.Server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		f.calls.Add(1)
		_, _ = io.Copy(io.Discard, r.Body) // or the server does not see the caller leave
		if halfway {
			_, _ = io.WriteString(w, "{")
			_ = http.NewResponseController(w).Flush()
		}
		<-r.Context().Done()
	}))
	t.Cleanup(f.Close)
	return f
}

// A slow provider, or a long queue for it, leaves the chain time to answer.
func TestTitlesSlowProviderLeavesTimeForTheChain(t *testing.T) {
	for name, queue := range map[string]time.Duration{"slow": 0, "queue": 400 * time.Millisecond} {
		asked := int32(1)
		if queue > 0 {
			asked = 0 // its turn would come after its share of the time
		}
		slow, chain := slowAI(t, false), newFakeAI(t, 200, `{"title":"Duna"}`)
		c := titlesOf(slow, chain)
		c.own.limiter = newProviderLimiter(map[string]int{chatProvider: 6000})
		c.own.limiter.nextFree[chatProvider] = time.Now().Add(queue)
		ctx, cancel := context.WithTimeout(context.Background(), 500*time.Millisecond)
		r, slot, err := c.IdentifyTitle(ctx, "x")
		cancel()
		if err != nil || r.Title != "Duna" || slot != "chain" {
			t.Errorf("%s: %+v from %q, %v", name, r, slot, err)
		}
		if n := slow.calls.Load(); n != asked {
			t.Errorf("%s: the slow one was asked %d times, want %d", name, n, asked)
		}
	}
}

func TestTitlesBlameForRunningOutOfTime(t *testing.T) {
	old := fairTitleTime
	defer func() { fairTitleTime = old }()
	for _, tc := range []struct {
		name    string
		fair    time.Duration
		cancel  bool
		halfway bool
		parked  bool
	}{
		{name: "had time enough", fair: time.Millisecond, parked: true},
		{name: "had too little", fair: time.Minute},
		{name: "stopped halfway through its answer", fair: time.Millisecond, halfway: true, parked: true},
		{name: "the caller left", fair: time.Millisecond, cancel: true},
	} {
		fairTitleTime = tc.fair
		ai := slowAI(t, tc.halfway)
		c := titlesOf(ai, ai)
		c.own = nil // one model of the chain
		for range breakerFailureThreshold {
			ctx, cancel := context.WithTimeout(context.Background(), 200*time.Millisecond)
			if tc.cancel {
				asked := ai.calls.Load()
				go func() {
					for ai.calls.Load() == asked && ctx.Err() == nil {
						time.Sleep(time.Millisecond)
					}
					cancel()
				}()
			}
			_, _, _ = c.IdentifyTitle(ctx, "x")
			cancel()
		}
		if n := ai.calls.Load(); n != breakerFailureThreshold {
			t.Errorf("%s: asked %d times", tc.name, n)
		}
		if s := c.Slots()[0]; c.breaker.available(s.Provider, s.ID) == tc.parked {
			t.Errorf("%s: set aside = %v", tc.name, !tc.parked)
		}
	}
}

// Six titles of one page all found the provider free and queued; the first 429
// speaks for the rest.
func TestTitlesAlreadyQueuedStopWhenTheProviderIsSetAside(t *testing.T) {
	limiter := newProviderLimiter(map[string]int{chatProvider: 300})
	began := time.Now()
	busy := &fakeAI{}
	busy.Server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		busy.calls.Add(1)
		for everyone := began.Add(5 * limiter.intervals[chatProvider]); time.Since(began) < 5*time.Second; time.Sleep(time.Millisecond) {
			limiter.mu.Lock()
			last := limiter.nextFree[chatProvider]
			limiter.mu.Unlock()
			if last.After(everyone) {
				break // all six have their turn
			}
		}
		w.WriteHeader(http.StatusTooManyRequests)
	}))
	t.Cleanup(busy.Close)
	c := titlesOf(busy, nil)
	c.own.limiter = limiter
	var wg sync.WaitGroup
	for range 6 {
		wg.Go(func() { _, _, _ = c.IdentifyTitle(context.Background(), "x") })
	}
	wg.Wait()
	if n := busy.calls.Load(); n != 1 {
		t.Fatalf("asked %d times", n)
	}
}

// With every model of the chain turned off, a ranking saved before that does not
// bring them back: the file names would go to a provider the operator gave up.
func TestTitlesSavedRankingKeepsTheChainOff(t *testing.T) {
	own, off := newFakeAI(t, http.StatusInternalServerError, ""), newFakeAI(t, 200, `{"title":"Duna"}`)
	c := NewTitles(config.AIConfig{
		Enabled:   true,
		Providers: map[string]config.AIProvider{"ollama": {BaseURL: off.URL}},
		Chain:     []config.AIChainSlot{{ID: "chain", Provider: "ollama", Model: "m", Disabled: true}},
	}, config.ChatAIConfig{BaseURL: own.URL, Model: "glm"})
	c.AdoptBenchmark([]SlotScore{{SlotID: "chain", Provider: "ollama", Model: "m", Samples: 3}})
	_, _, _ = c.IdentifyTitle(context.Background(), "x")
	if own.calls.Load() != 1 || off.calls.Load() != 0 {
		t.Fatalf("own asked %d times, the one turned off %d", own.calls.Load(), off.calls.Load())
	}
}
