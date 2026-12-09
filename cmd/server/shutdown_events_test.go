package main

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/lgldsilva/jackui/internal/events"
)

func TestShutdownClosesEventStreamBeforeDrain(t *testing.T) {
	hub := events.NewHub()
	ready := make(chan struct{})
	server := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		ch, unsub := hub.Subscribe(1)
		defer unsub()
		w.Header().Set("Content-Type", "text/event-stream")
		w.WriteHeader(http.StatusOK)
		w.(http.Flusher).Flush()
		close(ready)
		<-ch
	}))
	server.Start()
	defer server.Close()
	response, err := http.Get(server.URL)
	if err != nil {
		t.Fatal(err)
	}
	defer response.Body.Close()
	<-ready
	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	if err := shutdownHTTP(ctx, server.Config, hub, nil, uploadDrainTimeout); err != nil {
		t.Fatalf("shutdown: %v", err)
	}
}
