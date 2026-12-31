package main

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/gin-gonic/gin"

	"github.com/lgldsilva/jackui/internal/ai"
	"github.com/lgldsilva/jackui/internal/auth"
	"github.com/lgldsilva/jackui/internal/config"
	"github.com/lgldsilva/jackui/internal/mailer"
	"github.com/lgldsilva/jackui/internal/streamer"
	"github.com/lgldsilva/jackui/internal/transcode"
)

func chatAIClient(t *testing.T, provider, model, baseURL string) *ai.Client {
	t.Helper()
	return ai.New(config.AIConfig{
		Enabled: true,
		Providers: map[string]config.AIProvider{
			provider: {BaseURL: baseURL, APIKey: "k"},
		},
		Chain: []config.AIChainSlot{
			{ID: provider + ":" + model, Provider: provider, Model: model},
		},
	})
}

func authConfigChatEnabled(t *testing.T, r http.Handler) bool {
	t.Helper()
	w := httptest.NewRecorder()
	r.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/api/auth/config", nil))
	if w.Code != http.StatusOK {
		t.Fatalf("/api/auth/config status=%d body=%s", w.Code, w.Body.String())
	}
	var out struct {
		Enabled     bool `json:"enabled"`
		ChatEnabled bool `json:"chatEnabled"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &out); err != nil {
		t.Fatalf("decode auth config: %v", err)
	}
	return out.ChatEnabled
}

func TestChatConfigFlagAndInactiveRouterAccess(t *testing.T) {
	gin.SetMode(gin.TestMode)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = io.WriteString(w, `{"choices":[{"message":{"role":"assistant","content":"{\"action\":\"library\",\"title\":\"Duna\"}"}}]}`)
	}))
	defer srv.Close()

	mgr, err := transcode.NewHLSManager(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(mgr.Stop)
	tm := auth.NewTokenManager([]byte("test-secret-0123456789abcdef0123"), 15*time.Minute)
	deps := &appDeps{
		cfg:       &config.Config{Auth: config.AuthConfig{Enabled: true}, ChatEnabled: false},
		mlr:       mailer.New(config.SMTPConfig{}),
		streamSrv: streamer.NewForTesting(),
		hlsMgr:    mgr,
		tokenMgr:  tm,
		aiClient:  chatAIClient(t, "groq", "llama-test", srv.URL),
	}
	r := setupRouter(deps)
	if authConfigChatEnabled(t, r) {
		t.Fatal("chatEnabled must be false when JACKUI_CHAT_ENABLED is off")
	}

	userTok, _, _ := tm.SignAccess(&auth.User{ID: 1, Username: "ana", Role: auth.RoleUser})
	guestTok, _, _ := tm.SignAccess(&auth.User{ID: 2, Username: "visita", Role: auth.RoleGuest})
	adminTok, _, _ := tm.SignAccess(&auth.User{ID: 3, Username: "root", Role: auth.RoleAdmin})
	deviceTok, _, _ := tm.SignDeviceAccess(&auth.User{ID: 4, Username: "tv", Role: auth.RoleUser})

	callChat := func(tok string) int {
		req := httptest.NewRequest(http.MethodPost, "/api/chat/interpret", strings.NewReader(`{"message":"tenho Duna?"}`))
		if tok != "" {
			req.Header.Set("Authorization", "Bearer "+tok)
		}
		w := httptest.NewRecorder()
		r.ServeHTTP(w, req)
		return w.Code
	}

	// Feature off → 404 for authenticated user, 401 for unauthenticated.
	if got := callChat(""); got != http.StatusUnauthorized {
		t.Fatalf("unauth status=%d, want 401", got)
	}
	if got := callChat(userTok); got != http.StatusNotFound {
		t.Fatalf("disabled chat status=%d, want 404", got)
	}

	// Feature on with free slot and auth on.
	deps.cfg.ChatEnabled = true
	if !authConfigChatEnabled(t, r) {
		t.Fatal("chatEnabled must be true when flag, auth and free slot are set")
	}
	if got := callChat(guestTok); got != http.StatusForbidden {
		t.Fatalf("guest status=%d, want 403", got)
	}
	if got := callChat(userTok); got != http.StatusOK {
		t.Fatalf("user status=%d, want 200", got)
	}
	if got := callChat(adminTok); got != http.StatusOK {
		t.Fatalf("admin status=%d, want 200", got)
	}
	if got := callChat(deviceTok); got != http.StatusOK {
		t.Fatalf("paired device with search status=%d, want 200", got)
	}

	// Auth disabled → chatEnabled false and route returns 404.
	deps.cfg.Auth.Enabled = false
	if authConfigChatEnabled(t, r) {
		t.Fatal("chatEnabled must be false when auth is off")
	}
	if got := callChat(userTok); got != http.StatusNotFound {
		t.Fatalf("auth-off status=%d, want 404", got)
	}
}

func TestChatAuthConfigWithPaidOnlyChainAndNilClient(t *testing.T) {
	gin.SetMode(gin.TestMode)
	deps := &appDeps{
		cfg:      &config.Config{Auth: config.AuthConfig{Enabled: true}, ChatEnabled: true},
		mlr:      mailer.New(config.SMTPConfig{}),
		aiClient: nil,
	}
	if authConfigChatEnabled(t, setupRouter(deps)) {
		t.Fatal("chatEnabled must be false with nil AI client")
	}
	deps.aiClient = chatAIClient(t, "openrouter", "openai/gpt-4o", "http://127.0.0.1:1")
	if authConfigChatEnabled(t, setupRouter(deps)) {
		t.Fatal("chatEnabled must be false with paid-only AI chain")
	}
	deps.cfg.ChatAI = config.ChatAIConfig{BaseURL: "http://127.0.0.1:1/v1", Model: "m"}
	if !authConfigChatEnabled(t, setupRouter(deps)) {
		t.Fatal("chatEnabled must be true with a provider set for the chat")
	}
}

// With its own provider down, the route answers 503 and the title chain gets nothing.
func TestChatRouteKeepsToItsOwnProvider(t *testing.T) {
	free := false
	titles := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) { free = true }))
	defer titles.Close()
	own := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusBadGateway) }))
	defer own.Close()
	e := newActiveEnv(t, func(deps *appDeps) {
		deps.cfg.ChatEnabled = true
		deps.cfg.ChatAI = config.ChatAIConfig{BaseURL: own.URL, Model: "m"}
		deps.aiClient = chatAIClient(t, "groq", "llama-test", titles.URL)
	})
	e.want(t, call{"ana", "POST", "/api/chat/interpret", `{"message":"tenho Duna?"}`}, http.StatusServiceUnavailable)
	if free {
		t.Fatal("the message reached the title chain")
	}
}

// Full router access matrix with policy inactive and active (requires JACKUI_TEST_DATABASE_URL).
func TestChatAccessActiveAndInactive(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = io.WriteString(w, `{"choices":[{"message":{"role":"assistant","content":"{\"action\":\"library\",\"title\":\"Duna\"}"}}]}`)
	}))
	defer srv.Close()

	e := newActiveEnv(t, func(deps *appDeps) {
		deps.cfg.ChatEnabled = true
		deps.aiClient = chatAIClient(t, "groq", "llama-test", srv.URL)
	})
	body := `{"message":"tenho Duna?"}`
	check := func() {
		t.Helper()
		e.want(t, call{"nobody", "POST", "/api/chat/interpret", body}, http.StatusUnauthorized)
		e.want(t, call{"visita", "POST", "/api/chat/interpret", body}, http.StatusForbidden)
		e.want(t, call{"ana", "POST", "/api/chat/interpret", body}, http.StatusOK)
		e.want(t, call{"root", "POST", "/api/chat/interpret", body}, http.StatusOK)
		e.want(t, call{"tv", "POST", "/api/chat/interpret", body}, http.StatusOK)
	}
	tvTok, _, err := e.deps.tokenMgr.SignDeviceAccess(&auth.User{ID: e.ids["caio"], Username: "caio", Role: auth.RoleUser})
	if err != nil {
		t.Fatal(err)
	}
	e.tokens["tv"] = tvTok
	check()
	e.activate(t)
	check()

	// Deny Search for bia (user) and caio (paired device) → 403 once policy is active.
	e.want(t, call{"root", "PUT", "/api/auth/users/" + jsonInt(e.ids["bia"]) + "/permissions", `{"version":0,"overrides":{"search":false}}`}, http.StatusOK)
	e.want(t, call{"bia", "POST", "/api/chat/interpret", body}, http.StatusForbidden)
	e.want(t, call{"root", "PUT", "/api/auth/users/" + jsonInt(e.ids["caio"]) + "/permissions", `{"version":0,"overrides":{"search":false}}`}, http.StatusOK)
	e.want(t, call{"tv", "POST", "/api/chat/interpret", body}, http.StatusForbidden)
}

func jsonInt(v int) string {
	b, _ := json.Marshal(v)
	return string(b)
}
