package main

import (
	"context"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/lgldsilva/jackui/internal/events"
)

func TestShutdownBudgetFitsComposeGrace(t *testing.T) {
	path := filepath.Join("..", "..", "docker-compose.yml")
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read compose file: %v", err)
	}
	lines := strings.Split(string(data), "\n")
	inJackUI := false
	var raw string
	for _, line := range lines {
		if strings.TrimSpace(line) == "jackui:" && strings.HasPrefix(line, "  jackui:") {
			inJackUI = true
			continue
		}
		if inJackUI && strings.HasPrefix(line, "  ") && len(line) > 2 && line[2] != ' ' {
			break
		}
		if inJackUI && strings.HasPrefix(strings.TrimSpace(line), "stop_grace_period:") {
			parts := strings.SplitN(strings.TrimSpace(line), ":", 2)
			raw = strings.TrimSpace(parts[1])
			break
		}
	}
	if raw == "" {
		t.Fatalf("jackui stop_grace_period missing (raw value %q)", raw)
	}
	value := strings.TrimSpace(strings.SplitN(raw, "#", 2)[0])
	value = strings.Trim(value, "\"'")
	grace, err := time.ParseDuration(value)
	if err != nil {
		t.Fatalf("parse jackui stop_grace_period raw value %q: %v", raw, err)
	}
	if grace < shutdownBudget() {
		t.Fatalf("shutdown budget %s exceeds jackui stop_grace_period %s (raw %q)", shutdownBudget(), grace, raw)
	}
}

func TestShutdownHTTPClosesServer(t *testing.T) {
	ready := make(chan struct{})
	handlerDone := make(chan struct{})
	ts := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		close(ready)
		<-r.Context().Done()
		close(handlerDone)
	}))
	ts.Start()
	defer func() {
		ts.CloseClientConnections()
		ts.Close()
	}()
	clientResult := make(chan error, 1)
	go func() {
		_, err := http.Get(ts.URL)
		clientResult <- err
	}()
	<-ready
	ctx, cancel := context.WithTimeout(context.Background(), 50*time.Millisecond)
	defer cancel()
	_ = shutdownHTTP(ctx, ts.Config, events.NewHub())
	select {
	case <-handlerDone:
	case <-time.After(time.Second):
		t.Fatalf("in-flight handler still running after shutdownHTTP: active connections were not closed")
	}
	select {
	case err := <-clientResult:
		if err == nil {
			t.Fatal("client request unexpectedly succeeded")
		}
	case <-time.After(time.Second):
		t.Fatal("client request did not return after shutdownHTTP")
	}
}
