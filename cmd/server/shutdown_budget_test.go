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

// This checks the named shutdown budget against jackui's compose grace period.
// It cannot detect duration literals at context.WithTimeout call sites; call sites must use the constants (verified by the grep documented in the PR, not by CI).
func TestShutdownBudgetFitsComposeGrace(t *testing.T) {
	path := filepath.Join("..", "..", "docker-compose.yml")
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read compose file: %v", err)
	}
	lines := strings.Split(string(data), "\n")
	inJackUI := false
	serviceFound := false
	var raw string
	for _, line := range lines {
		if strings.TrimSpace(line) == "jackui:" && strings.HasPrefix(line, "  jackui:") {
			inJackUI = true
			serviceFound = true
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
	if !serviceFound {
		t.Fatal("jackui service not found in docker-compose.yml")
	}
	if raw == "" {
		t.Fatal("jackui stop_grace_period missing under the jackui service")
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

// T1.7: an in-flight local upload must be drained before the server is
// force-closed — the short general HTTP drain expiring must not cut the
// upload mid-write. The handler here only finishes once released, after the
// short drain has expired; the client must still receive its 200.
func TestShutdownHTTPDrainsInFlightUploadBeforeClose(t *testing.T) {
	ready := make(chan struct{})
	release := make(chan struct{})
	uploads := newUploadTracker()
	ts := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		defer uploads.dec() // the trackUploads middleware's defer, at handler end
		close(ready)
		<-release
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte("done"))
	}))
	ts.Start()
	defer ts.Close()

	uploads.inc()

	type result struct {
		status int
		body   string
		err    error
	}
	clientDone := make(chan result, 1)
	go func() {
		resp, err := http.Get(ts.URL)
		if err != nil {
			clientDone <- result{err: err}
			return
		}
		defer resp.Body.Close()
		buf := make([]byte, 4)
		n, _ := resp.Body.Read(buf)
		clientDone <- result{status: resp.StatusCode, body: string(buf[:n])}
	}()
	<-ready

	shutdownDone := make(chan error, 1)
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 30*time.Millisecond)
		defer cancel()
		shutdownDone <- shutdownHTTP(ctx, ts.Config, events.NewHub(), uploads, 2*time.Second)
	}()
	// Let the short drain expire, then let the upload finish.
	time.Sleep(80 * time.Millisecond)
	close(release)

	select {
	case res := <-clientDone:
		if res.err != nil {
			t.Fatalf("upload client was cut off during shutdown: %v", res.err)
		}
		if res.status != http.StatusOK || res.body != "done" {
			t.Fatalf("upload client got status=%d body=%q, want 200 %q", res.status, res.body, "done")
		}
	case <-time.After(3 * time.Second):
		t.Fatal("upload client never answered")
	}
	if err := <-shutdownDone; err != nil {
		t.Fatalf("shutdownHTTP (upload drained) returned error: %v", err)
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
	if err := shutdownHTTP(ctx, ts.Config, events.NewHub(), nil, uploadDrainTimeout); err != nil {
		t.Fatalf("designed drain expiry returned an error: %v", err)
	}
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
