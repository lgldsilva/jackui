package handlers

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/lgldsilva/jackui/internal/auth"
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

type readyRecorder struct {
	*httptest.ResponseRecorder
	ready chan struct{}
	once  sync.Once
}

func (r *readyRecorder) Flush() { r.ResponseRecorder.Flush(); r.once.Do(func() { close(r.ready) }) }

func TestEventsStreamAdminReceivesOtherUsers(t *testing.T) {
	gin.SetMode(gin.TestMode)
	for _, tc := range []struct {
		name, role string
		receives   bool
	}{{"admin", "admin", true}, {"user", "user", false}} {
		t.Run(tc.name, func(t *testing.T) {
			hub := events.NewHub()
			defer hub.Close()
			r := gin.New()
			r.Use(func(c *gin.Context) {
				c.Set("auth.claims", &auth.Claims{UserID: 1, Role: auth.Role(tc.role)})
				c.Next()
			})
			r.GET("/", EventsStream(hub))
			ctx, cancel := context.WithCancel(context.Background())
			req := httptest.NewRequest(http.MethodGet, "/", nil).WithContext(ctx)
			w := &readyRecorder{ResponseRecorder: httptest.NewRecorder(), ready: make(chan struct{})}
			done := make(chan struct{})
			go func() { r.ServeHTTP(w, req); close(done) }()
			<-w.ready
			hub.PublishUser(2, "transfers", nil)
			hub.Close()
			<-done
			cancel()
			if got := strings.Contains(w.Body.String(), "event: transfers"); got != tc.receives {
				t.Fatalf("received=%v want %v", got, tc.receives)
			}
		})
	}
}
