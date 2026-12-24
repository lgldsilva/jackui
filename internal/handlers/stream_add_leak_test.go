package handlers

import (
	"bytes"
	"context"
	"encoding/json"
	"log"
	"net"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"

	"github.com/gin-gonic/gin"

	"github.com/lgldsilva/jackui/internal/downloads"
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

// The dedup check resolves the same caller-supplied source before a download.
func TestDedupCheck_FetchFailureIsGeneric(t *testing.T) {
	jackett := closedLoopbackAddr(t)
	s := streamer.NewForTesting()
	s.UpdateJackett("http://"+jackett, "SUPERSECRETKEY")
	body, _ := json.Marshal(map[string]string{"magnet": "http://" + jackett + "/dl/x"})
	c, w := dedupCtx(t, 1, "alice", string(body))

	DedupCheck(s, nil, nil)(c)

	if w.Code != http.StatusBadGateway || w.Body.String() != genericStreamAddFetchFailure {
		t.Fatalf("status %d body %s, want 502 %s", w.Code, w.Body.String(), genericStreamAddFetchFailure)
	}
}

// Errors that are not fetch failures keep their (non-sensitive) detail.
func TestStreamAdd_NonFetchErrorKeepsDetail(t *testing.T) {
	w, _ := postStreamAdd(t, streamer.NewForTesting(), "ftp://example.org/x.torrent")

	if w.Code != http.StatusBadGateway || !strings.Contains(w.Body.String(), "unsupported source") {
		t.Fatalf("status %d body %s, want 502 with the unsupported-source detail", w.Code, w.Body.String())
	}
}

func TestSourcePreview(t *testing.T) {
	magnet := "magnet:?xt=urn:btih:" + strings.Repeat("a", 40)
	cases := map[string]string{
		"https://jackett.lan:9117/dl/x?apikey=K&path=P":   "https://jackett.lan:9117",
		"  http://10.0.0.1:9/x.torrent":                   "http://10.0.0.1:9",
		"\ufeffhttps://t.lan/dl/x?passkey=P":              "https://t.lan",
		magnet:                                            magnet,
		magnet + "&dn=x&tr=https://t.co/PASSKEY/announce": magnet,
		"magnet:?tr=https://t.co/PASSKEY/announce&" + magnet[len("magnet:?"):]: magnet,
		"magnet:?tr=https://t.co/PASSKEY/announce":                             "(unparseable magnet)",
		"jackett:9117/dl/x/?jackett_apikey=PASSKEY":                            "(neither a magnet nor an http(s) URL)",
		"https://tracker.example/PRIVATEPASS/%zz":                              "(unparseable http(s) URL)",
		"HTTP://tracker.example/PRIVATEPASS/%zz":                               "(unparseable http(s) URL)",
		// "Ⱥ" grows in lower case: an index into that text overruns this one.
		strings.Repeat("Ⱥ", 20) + "magnet:?xt=x":                                          "(unparseable magnet)",
		"magnet:?xt=urn:btmh:1220" + strings.Repeat("a", 64) + "&tr=https://t.co/PASSKEY": "(v2 magnet)",
	}
	for in, want := range cases {
		if got := sourcePreview(in); got != want {
			t.Errorf("sourcePreview(%q) = %q, want %q", in, got, want)
		}
	}
}

// The downloads recheck re-attaches a dropped torrent from its stored source,
// which for a stripped Jackett /dl/ link gets the apikey injected again.
func TestDownloadsRecheck_FetchFailureIsGeneric(t *testing.T) {
	jackett := closedLoopbackAddr(t)
	s := streamer.NewForTesting()
	s.UpdateJackett("http://"+jackett, "SUPERSECRETKEY")
	store := dedupStore(t)
	d, err := store.Create(context.Background(), downloads.Download{
		UserID: 1, InfoHash: hgAValidHash, Name: "x", Magnet: "http://" + jackett + "/dl/x",
	})
	if err != nil {
		t.Fatalf("Create: %v", err)
	}
	c, w := dedupCtx(t, 1, "alice", "")
	c.Params = gin.Params{{Key: "id", Value: strconv.Itoa(d.ID)}}

	DownloadsRecheck(store, s)(c)

	if w.Code != http.StatusBadGateway || w.Body.String() != genericStreamAddFetchFailure {
		t.Fatalf("status %d body %s, want 502 %s", w.Code, w.Body.String(), genericStreamAddFetchFailure)
	}
}
