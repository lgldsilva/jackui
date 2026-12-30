package chat

import (
	"bytes"
	"encoding/json"
	"io"
	"log"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/gin-gonic/gin"

	"github.com/lgldsilva/jackui/internal/ai"
	"github.com/lgldsilva/jackui/internal/auth"
	"github.com/lgldsilva/jackui/internal/config"
	"github.com/lgldsilva/jackui/internal/middleware"
)

func newTestAIClient(t *testing.T, provider, model, baseURL string) *ai.Client {
	t.Helper()
	cfg := config.AIConfig{
		Enabled: true,
		Providers: map[string]config.AIProvider{
			provider: {BaseURL: baseURL, APIKey: "k"},
		},
		Chain: []config.AIChainSlot{
			{ID: provider + ":" + model, Provider: provider, Model: model},
		},
	}
	c := ai.New(cfg)
	if c == nil {
		t.Fatal("expected non-nil AI client")
	}
	return c
}

func newChatRouter(h *Handler, tm *auth.TokenManager) *gin.Engine {
	gin.SetMode(gin.TestMode)
	r := gin.New()
	api := r.Group("/api")
	if tm != nil {
		api.Use(auth.Required(tm))
		api.Use(auth.GuestRestrict())
	}
	api.POST("/chat/interpret", middleware.BodyLimit(MaxBodyBytes, nil), h.Interpret())
	return r
}

func signToken(t *testing.T, tm *auth.TokenManager, uid int, role auth.Role) string {
	t.Helper()
	tok, _, err := tm.SignAccess(&auth.User{ID: uid, Username: "u" + strconv.Itoa(uid), Role: role})
	if err != nil {
		t.Fatal(err)
	}
	return tok
}

func TestChatPrivacyNoLeakInErrorOrLog(t *testing.T) {
	const (
		msgSentinel      = "PRIVACY_MSG_SENTINEL_12345"
		fileSentinel     = "PRIVACY_FILE_SENTINEL_67890.mkv"
		resultSentinel   = "PRIVACY_RESULT_SENTINEL_ABCDE"
		magnetSentinel   = "magnet:?xt=urn:btih:deadbeefdeadbeefdeadbeefdeadbeefdeadbeef"
		providerResponse = `{"error":{"message":"echo ` + msgSentinel + `"}}`
	)

	var seenBody string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		raw, _ := io.ReadAll(r.Body)
		seenBody = string(raw)
		w.WriteHeader(http.StatusInternalServerError)
		_, _ = w.Write([]byte(providerResponse))
	}))
	defer srv.Close()

	var logBuf bytes.Buffer
	origLog := log.Writer()
	origSlog := slog.Default()
	log.SetOutput(&logBuf)
	slog.SetDefault(slog.New(slog.NewTextHandler(&logBuf, nil)))
	defer func() {
		log.SetOutput(origLog)
		slog.SetDefault(origSlog)
	}()

	tm := auth.NewTokenManager([]byte("test-secret-0123456789abcdef0123"), 15*time.Minute)
	aiClient := newTestAIClient(t, "groq", "llama-test", srv.URL)
	h := NewHandler(aiClient, func() bool { return true })
	gin.SetMode(gin.TestMode)
	r := gin.New()
	var ginErrs []string
	r.Use(middleware.SlogAccessLog(slog.Default(), nil), auth.Required(tm), func(c *gin.Context) {
		c.Next()
		ginErrs = append(ginErrs, c.Errors.Errors()...)
	})
	r.POST("/api/chat/interpret", h.Interpret())
	tok := signToken(t, tm, 7, auth.RoleUser)

	// Attempting to pass extra sentinel fields (filename/result/magnet) must fail 400
	// without ever reaching the AI provider.
	badPayload, _ := json.Marshal(map[string]any{
		"message":  "tenho Duna?",
		"filename": fileSentinel,
		"result":   resultSentinel,
		"magnet":   magnetSentinel,
	})
	req := httptest.NewRequest(http.MethodPost, "/api/chat/interpret", bytes.NewReader(badPayload))
	req.Header.Set("Authorization", "Bearer "+tok)
	w := httptest.NewRecorder()
	r.ServeHTTP(w, req)
	if w.Code != http.StatusBadRequest {
		t.Fatalf("extra fields status=%d body=%s, want 400", w.Code, w.Body.String())
	}
	if seenBody != "" {
		t.Fatalf("provider should not have been called for invalid body, saw %s", seenBody)
	}

	// Normal request whose provider echoes the user's message in an error must
	// return 503 with a fixed message and log nothing about the message.
	body, _ := json.Marshal(map[string]any{"message": msgSentinel})
	req = httptest.NewRequest(http.MethodPost, "/api/chat/interpret", bytes.NewReader(body))
	req.Header.Set("Authorization", "Bearer "+tok)
	w = httptest.NewRecorder()
	r.ServeHTTP(w, req)

	if w.Code != http.StatusServiceUnavailable {
		t.Fatalf("provider failure status=%d body=%s, want 503", w.Code, w.Body.String())
	}
	if strings.Contains(w.Body.String(), msgSentinel) {
		t.Fatalf("response leaked message sentinel: %s", w.Body.String())
	}
	if !strings.Contains(logBuf.String(), "http request") {
		t.Fatal("the access log is not under test")
	}
	if strings.Contains(logBuf.String(), msgSentinel) {
		t.Fatalf("logs leaked message sentinel: %s", logBuf.String())
	}
	if strings.Contains(seenBody, fileSentinel) || strings.Contains(seenBody, resultSentinel) || strings.Contains(seenBody, magnetSentinel) {
		t.Fatalf("provider request leaked unrelated sentinel: %s", seenBody)
	}
	if len(ginErrs) != 0 {
		t.Fatalf("unexpected gin context errors: %v", ginErrs)
	}
}

func TestChatRequestValidationAndBodyLimit(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = io.WriteString(w, `{"choices":[{"message":{"role":"assistant","content":"{\"action\":\"library\",\"title\":\"Duna\"}"}}]}`)
	}))
	defer srv.Close()

	tm := auth.NewTokenManager([]byte("test-secret-0123456789abcdef0123"), 15*time.Minute)
	h := NewHandler(newTestAIClient(t, "groq", "llama-test", srv.URL), func() bool { return true })
	r := newChatRouter(h, tm)
	tok := signToken(t, tm, 1, auth.RoleUser)

	post := func(body io.Reader, contentLen int64) *httptest.ResponseRecorder {
		req := httptest.NewRequest(http.MethodPost, "/api/chat/interpret", body)
		req.Header.Set("Authorization", "Bearer "+tok)
		req.ContentLength = contentLen
		w := httptest.NewRecorder()
		r.ServeHTTP(w, req)
		return w
	}

	// Declared Content-Length > 4096 → 413
	big := `{"message":"` + strings.Repeat("a", MaxBodyBytes) + `"}`
	if w := post(strings.NewReader(big), int64(len(big))); w.Code != http.StatusRequestEntityTooLarge {
		t.Fatalf("big declared body status=%d, want 413", w.Code)
	}
	// Unknown Content-Length (chunked) > 4096 → 413 via MaxBytesError
	if w := post(strings.NewReader(big), -1); w.Code != http.StatusRequestEntityTooLarge {
		t.Fatalf("big chunked body status=%d, want 413", w.Code)
	}
	// Trailing JSON object → 400
	two := `{"message":"duna"}{"message":"extra"}`
	if w := post(strings.NewReader(two), int64(len(two))); w.Code != http.StatusBadRequest {
		t.Fatalf("two JSON objects status=%d, want 400", w.Code)
	}
	// Trailing padding exceeding 4096 without Content-Length → 413
	pad := `{"message":"duna"}` + strings.Repeat(" ", MaxBodyBytes)
	if w := post(strings.NewReader(pad), -1); w.Code != http.StatusRequestEntityTooLarge {
		t.Fatalf("trailing overflow status=%d, want 413", w.Code)
	}
	// Empty/whitespace message → 400
	if w := post(strings.NewReader(`{"message":"   "}`), -1); w.Code != http.StatusBadRequest {
		t.Fatalf("blank message status=%d, want 400", w.Code)
	}
	// 501 runes → 400; 500 accented runes (1000 bytes) → 200
	tooMany := `{"message":"` + strings.Repeat("é", 501) + `"}`
	if w := post(strings.NewReader(tooMany), int64(len(tooMany))); w.Code != http.StatusBadRequest {
		t.Fatalf("501 runes status=%d, want 400", w.Code)
	}
	exact500 := `{"message":"` + strings.Repeat("é", 500) + `"}`
	if w := post(strings.NewReader(exact500), int64(len(exact500))); w.Code != http.StatusOK {
		t.Fatalf("500 runes status=%d body=%s, want 200", w.Code, w.Body.String())
	}
	// previous carrying aliases/suggestions → 400
	badPrev := `{"message":"e em 4K?","previous":{"action":"search","title":"Duna","aliases":["Dune"]}}`
	if w := post(strings.NewReader(badPrev), int64(len(badPrev))); w.Code != http.StatusBadRequest {
		t.Fatalf("previous with aliases status=%d, want 400", w.Code)
	}
	// previous with invalid action → 400
	badAct := `{"message":"e em 4K?","previous":{"action":"drop","title":"Duna"}}`
	if w := post(strings.NewReader(badAct), int64(len(badAct))); w.Code != http.StatusBadRequest {
		t.Fatalf("previous invalid action status=%d, want 400", w.Code)
	}
	// valid previous → 200
	okPrev := `{"message":"e em 4K?","previous":{"action":"search","title":"Duna","year":2024,"kind":"movie"}}`
	if w := post(strings.NewReader(okPrev), int64(len(okPrev))); w.Code != http.StatusOK {
		t.Fatalf("valid previous status=%d body=%s, want 200", w.Code, w.Body.String())
	}
}

func TestChatLimiterQuotasAndCleanup(t *testing.T) {
	l := NewLimiter()
	cur := time.Date(2026, 12, 30, 12, 0, 0, 0, time.UTC)
	l.now = func() time.Time { return cur }

	// Concurrent limit = 1; entry must stay in map while in flight.
	rel, _, ok := l.acquire(1)
	if !ok {
		t.Fatal("first acquire must succeed")
	}
	if _, wait, ok := l.acquire(1); ok || wait < time.Second {
		t.Fatalf("concurrent acquire should fail with >=1s wait, got ok=%v wait=%v", ok, wait)
	}
	l.pruneIdleLocked(cur.Add(2*time.Hour), 0)
	if l.users[1] == nil {
		t.Fatal("in-flight bucket must not be evicted")
	}
	rel()
	rel() // idempotent

	// Minute limit = 10 (1 already consumed, even if cancelled).
	for i := 1; i < defaultPerMinute; i++ {
		r, _, ok := l.acquire(1)
		if !ok {
			t.Fatalf("acquire %d within minute limit failed", i+1)
		}
		r()
	}
	if _, wait, ok := l.acquire(1); ok || wait <= 0 {
		t.Fatalf("11th acquire within minute should fail, got ok=%v wait=%v", ok, wait)
	}

	// After 1 minute, minute window clears but day window still keeps the bucket.
	cur = cur.Add(minuteWindow + time.Second)
	l.mu.Lock()
	l.pruneIdleLocked(cur, 0)
	stillPresent := l.users[1] != nil
	l.mu.Unlock()
	if !stillPresent {
		t.Fatal("bucket with active day window must stay in map")
	}

	// Exhaust remaining 190/day across 20 more minutes.
	admitted := 10
	for admitted < defaultPerDay {
		cur = cur.Add(minuteWindow + time.Second)
		for i := 0; i < defaultPerMinute && admitted < defaultPerDay; i++ {
			r, _, ok := l.acquire(1)
			if !ok {
				t.Fatalf("day acquire %d failed unexpectedly", admitted+1)
			}
			r()
			admitted++
		}
	}
	cur = cur.Add(minuteWindow + time.Second)
	if _, wait, ok := l.acquire(1); ok || wait <= time.Hour {
		t.Fatalf("201st acquire within day should fail with long wait, got ok=%v wait=%v", ok, wait)
	}

	// Once both windows expire and nothing is in flight, the entry is deleted.
	cur = cur.Add(dayWindow + time.Minute)
	l.mu.Lock()
	l.pruneIdleLocked(cur, 0)
	_, exists := l.users[1]
	l.mu.Unlock()
	if exists {
		t.Fatal("expired idle bucket should be removed from map")
	}
}

func TestChatHandlerRateLimitReturns429WithRetryAfter(t *testing.T) {
	started := make(chan struct{})
	gate := make(chan struct{})
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		select {
		case <-started:
		default:
			close(started)
		}
		<-gate
		_, _ = io.WriteString(w, `{"choices":[{"message":{"role":"assistant","content":"{\"action\":\"library\",\"title\":\"Duna\"}"}}]}`)
	}))
	defer srv.Close()

	tm := auth.NewTokenManager([]byte("test-secret-0123456789abcdef0123"), 15*time.Minute)
	h := NewHandler(newTestAIClient(t, "groq", "llama-test", srv.URL), func() bool { return true })
	r := newChatRouter(h, tm)
	tok := signToken(t, tm, 42, auth.RoleUser)

	var wg sync.WaitGroup
	wg.Add(1)
	go func() {
		defer wg.Done()
		req := httptest.NewRequest(http.MethodPost, "/api/chat/interpret", strings.NewReader(`{"message":"duna"}`))
		req.Header.Set("Authorization", "Bearer "+tok)
		r.ServeHTTP(httptest.NewRecorder(), req)
	}()

	<-started
	req := httptest.NewRequest(http.MethodPost, "/api/chat/interpret", strings.NewReader(`{"message":"outra"}`))
	req.Header.Set("Authorization", "Bearer "+tok)
	w := httptest.NewRecorder()
	r.ServeHTTP(w, req)
	close(gate)
	wg.Wait()

	if w.Code != http.StatusTooManyRequests {
		t.Fatalf("concurrent request status=%d, want 429", w.Code)
	}
	if w.Header().Get("Retry-After") == "" {
		t.Fatal("429 response must include Retry-After header")
	}
}

func TestChatDisabledReturns404AndNoAuthReturns401(t *testing.T) {
	tm := auth.NewTokenManager([]byte("test-secret-0123456789abcdef0123"), 15*time.Minute)
	h := NewHandler(nil, func() bool { return false })
	r := newChatRouter(h, tm)

	tok := signToken(t, tm, 1, auth.RoleUser)
	req := httptest.NewRequest(http.MethodPost, "/api/chat/interpret", strings.NewReader(`{"message":"duna"}`))
	req.Header.Set("Authorization", "Bearer "+tok)
	w := httptest.NewRecorder()
	r.ServeHTTP(w, req)
	if w.Code != http.StatusNotFound {
		t.Fatalf("disabled chat status=%d, want 404", w.Code)
	}

	// Without TokenManager (auth disabled middleware absent), handler returns 401 when flag on.
	hOn := NewHandler(newTestAIClient(t, "groq", "m", "http://127.0.0.1:1"), func() bool { return true })
	rNoAuth := newChatRouter(hOn, nil)
	req = httptest.NewRequest(http.MethodPost, "/api/chat/interpret", strings.NewReader(`{"message":"duna"}`))
	w = httptest.NewRecorder()
	rNoAuth.ServeHTTP(w, req)
	if w.Code != http.StatusUnauthorized {
		t.Fatalf("missing user ctx status=%d, want 401", w.Code)
	}
}

func TestChatAvailableHelper(t *testing.T) {
	if Available(true, true, nil) {
		t.Fatal("nil client must not be available")
	}
	if Available(false, true, newTestAIClient(t, "groq", "m", "http://127.0.0.1:1")) {
		t.Fatal("flag off must not be available")
	}
	if Available(true, false, newTestAIClient(t, "groq", "m", "http://127.0.0.1:1")) {
		t.Fatal("auth off must not be available")
	}
	paidOnly := newTestAIClient(t, "openrouter", "openai/gpt-4o", "http://127.0.0.1:1")
	if Available(true, true, paidOnly) {
		t.Fatal("paid-only chain must not be available")
	}
	if !Available(true, true, newTestAIClient(t, "groq", "llama-test", "http://127.0.0.1:1")) {
		t.Fatal("flag+auth+free slot must be available")
	}
}

func TestRespondInterpretErrorBranches(t *testing.T) {
	gin.SetMode(gin.TestMode)
	for _, tc := range []struct {
		err     error
		want    int
		contain string
	}{
		{ai.ErrNoFreeSlot, http.StatusNotFound, "chat not available"},
		{ai.ErrInterpretBusy, http.StatusServiceUnavailable, "try again"},
		{ai.ErrInterpretUnavailable, http.StatusServiceUnavailable, "chat unavailable"},
	} {
		w := httptest.NewRecorder()
		c, _ := gin.CreateTestContext(w)
		respondInterpretError(c, tc.err)
		if w.Code != tc.want || !strings.Contains(w.Body.String(), tc.contain) {
			t.Errorf("%v: status=%d body=%s, want %d containing %q", tc.err, w.Code, w.Body.String(), tc.want, tc.contain)
		}
	}
}

func TestLimiterReportsTheLongestWait(t *testing.T) {
	now := time.Date(2026, 1, 1, 12, 0, 0, 0, time.UTC)
	l := NewLimiter()
	l.now = func() time.Time { return now }
	l.perMinute, l.perDay = 1, 1
	release, _, ok := l.acquire(1)
	if !ok {
		t.Fatal("first request refused")
	}
	release()
	if _, wait, ok := l.acquire(1); ok || wait != dayWindow {
		t.Fatalf("wait %v ok=%v, want the daily quota's %v", wait, ok, dayWindow)
	}
}
