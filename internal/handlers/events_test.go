package handlers

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/lgldsilva/jackui/internal/events"
)

func TestEventsStreamDeliversEventAndExitsOnCancel(t *testing.T) {
	gin.SetMode(gin.TestMode)
	hub := events.NewHub()
	defer hub.Close()

	r := gin.New()
	r.GET("/api/events", EventsStream(hub))

	ctx, cancel := context.WithCancel(context.Background())
	req := httptest.NewRequest(http.MethodGet, "/api/events", nil).WithContext(ctx)
	w := httptest.NewRecorder()

	done := make(chan struct{})
	go func() {
		defer close(done)
		r.ServeHTTP(w, req)
	}()

	time.Sleep(30 * time.Millisecond)
	hub.PublishAll("transfers", map[string]string{"status": "done"})
	time.Sleep(30 * time.Millisecond)
	cancel()

	select {
	case <-done:
	case <-time.After(2 * time.Second):
		t.Fatal("EventsStream did not exit on context cancel")
	}

	if got := w.Header().Get("Content-Type"); !strings.Contains(got, "text/event-stream") {
		t.Fatalf("Content-Type = %q, want text/event-stream", got)
	}
	body := w.Body.String()
	if !strings.Contains(body, ": connected") || !strings.Contains(body, "event: transfers") {
		t.Fatalf("unexpected SSE body: %q", body)
	}
}
