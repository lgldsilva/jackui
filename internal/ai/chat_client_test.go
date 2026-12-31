package ai

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/lgldsilva/jackui/internal/config"
)

func TestNewChatUsesOnlyItsOwnProvider(t *testing.T) {
	var auth, body string
	own := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		auth, body = r.Header.Get("Authorization"), string(b)
		_, _ = io.WriteString(w, `{"choices":[{"message":{"content":"{\"action\":\"library\",\"title\":\"Duna\"}"}}]}`)
	}))
	defer own.Close()

	titles := freeClientForSlots(Slot{ID: "free", Provider: "groq", BaseURL: "http://127.0.0.1:1", Free: true})
	c := NewChat(config.ChatAIConfig{BaseURL: own.URL + "/v1", Model: "glm-5.3-flash", APIKey: "k"}, titles)
	res, err := c.Interpret(context.Background(), "tenho Duna?", nil)
	if err != nil || res.Title != "Duna" {
		t.Fatalf("res=%+v err=%v", res, err)
	}
	if auth != "Bearer k" || !strings.Contains(body, `"model":"glm-5.3-flash"`) {
		t.Fatalf("auth=%q body=%s", auth, body)
	}
	if len(titles.Slots()) != 1 || len(c.Slots()) != 1 {
		t.Fatal("the two chains must stay apart")
	}
}

func TestNewChatNeverFallsBackToTheTitleChain(t *testing.T) {
	called := false
	free := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) { called = true }))
	defer free.Close()
	down := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusBadGateway) }))
	defer down.Close()

	titles := freeClientForSlots(Slot{ID: "free", Provider: "groq", BaseURL: free.URL, Free: true})
	c := NewChat(config.ChatAIConfig{BaseURL: down.URL, Model: "m"}, titles)
	if _, err := c.Interpret(context.Background(), "tenho Duna?", nil); err == nil || called {
		t.Fatalf("err=%v, title chain called=%v", err, called)
	}
}

func TestNewChatWithoutUsableProvider(t *testing.T) {
	titles := freeClientForSlots(Slot{ID: "free", Provider: "groq", Free: true})
	if NewChat(config.ChatAIConfig{}, titles) != titles {
		t.Fatal("nothing set: the chat uses the title chain")
	}
	// A half-written setting must not send what the user types to another provider.
	for _, cfg := range []config.ChatAIConfig{
		{Model: "m"}, {APIKey: "k"}, {BaseURL: "http://bridge/v1"},
		{BaseURL: "bridge:32125/v1", Model: "m"}, {BaseURL: "ftp://bridge/v1", Model: "m"}, {BaseURL: "http://", Model: "m"},
	} {
		if c := NewChat(cfg, titles); c != nil {
			t.Fatalf("%+v must leave the chat without AI", cfg)
		}
	}
}

func TestNewChatDoesNotFollowRedirects(t *testing.T) {
	called := false
	other := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) { called = true }))
	defer other.Close()
	own := httptest.NewServer(http.RedirectHandler(other.URL, http.StatusTemporaryRedirect))
	defer own.Close()
	c := NewChat(config.ChatAIConfig{BaseURL: own.URL, Model: "m", APIKey: "k"}, nil)
	if _, err := c.Interpret(context.Background(), "tenho Duna?", nil); err == nil || called {
		t.Fatalf("err=%v, message sent elsewhere=%v", err, called)
	}
}
