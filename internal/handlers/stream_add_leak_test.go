package handlers

import (
	"bytes"
	"encoding/json"
	"log"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/gin-gonic/gin"

	"github.com/lgldsilva/jackui/internal/streamer"
)

// POST /api/stream/add accepts a .torrent URL from any account (guests are
// allowlisted). When the server-side fetch fails, the caller must not get the
// URL back — for Jackett links the server injects the apikey into it — nor
// learn how an internal name resolves or what status a target answered.

const genericStreamAddFetchFailure = `{"code":"bad_gateway","error":"failed to fetch .torrent"}`

func postStreamAdd(t *testing.T, s *streamer.Streamer, source string) (*httptest.ResponseRecorder, string) {
	t.Helper()
	var logs bytes.Buffer
	prev := log.Writer()
	log.SetOutput(&logs)
	t.Cleanup(func() { log.SetOutput(prev) })

	gin.SetMode(gin.TestMode)
	body, _ := json.Marshal(map[string]string{"magnet": source})
	w := invokeCoverageHandler(t, StreamAdd(s, nil), http.MethodPost, "/api/stream/add", string(body))
	return w, logs.String()
}

func closedLoopbackAddr(t *testing.T) string {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen: %v", err)
	}
	addr := ln.Addr().String()
	_ = ln.Close()
	return addr
}

func TestStreamAddLeak_JackettAPIKeyNeverReachesCallerOrLog(t *testing.T) {
	jackett := closedLoopbackAddr(t) // Jackett down
	s := streamer.NewForTesting()
	s.UpdateJackett("http://"+jackett, "SUPERSECRETKEY")

	w, logs := postStreamAdd(t, s, "http://"+jackett+"/dl/indexer/?path=PRIVATEPATH")

	if w.Code != http.StatusBadGateway || w.Body.String() != genericStreamAddFetchFailure {
		t.Errorf("status %d body %s, want 502 %s", w.Code, w.Body.String(), genericStreamAddFetchFailure)
	}
	for _, secret := range []string{"SUPERSECRETKEY", "PRIVATEPATH"} {
		if strings.Contains(w.Body.String(), secret) || strings.Contains(logs, secret) {
			t.Errorf("%s leaked; body=%s log=%q", secret, w.Body.String(), logs)
		}
	}
	if !strings.Contains(logs, jackett) {
		t.Errorf("server log should still name the failing host:port, got %q", logs)
	}
}

func TestStreamAddLeak_PrivateTargetNotDisclosed(t *testing.T) {
	w, _ := postStreamAdd(t, streamer.NewForTesting(), "http://10.0.0.1:9/x.torrent")

	if w.Body.String() != genericStreamAddFetchFailure {
		t.Errorf("body %s, want only %s (no resolved address)", w.Body.String(), genericStreamAddFetchFailure)
	}
}

func TestStreamAddLeak_UpstreamStatusNotEchoed(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusTeapot)
	}))
	defer srv.Close()
	s := streamer.NewForTesting()
	s.UpdateJackett(srv.URL, "") // trusted, so the fetch reaches the server

	w, logs := postStreamAdd(t, s, srv.URL+"/dl/x")

	if w.Body.String() != genericStreamAddFetchFailure {
		t.Errorf("body %s, want only %s (no upstream status)", w.Body.String(), genericStreamAddFetchFailure)
	}
	if !strings.Contains(logs, "418") {
		t.Errorf("the status belongs in the server log, got %q", logs)
	}
}
