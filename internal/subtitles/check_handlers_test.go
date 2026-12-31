package subtitles_test

import (
	"encoding/base64"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/lgldsilva/jackui/internal/config"
	"github.com/lgldsilva/jackui/internal/handlers"
	lh "github.com/lgldsilva/jackui/internal/handlers/local"
	"github.com/lgldsilva/jackui/internal/local"
	"github.com/lgldsilva/jackui/internal/middleware"
	"github.com/lgldsilva/jackui/internal/streamer"
	"github.com/lgldsilva/jackui/internal/subtitles"
)

type playback struct {
	*gin.Engine
	subtitles.HandlerFixture
	key, play, poll string
}

func newPlayback(t *testing.T, disk bool, hold func(), reason string) playback {
	t.Helper()
	f := subtitles.NewHandlerFixture(t, hold, reason)
	cfg := &config.Config{Subtitles: config.SubtitlesConfig{AutoFetch: true}}
	r := gin.New()
	r.Use(middleware.Incognito())
	if disk {
		root := t.TempDir()
		if err := os.WriteFile(filepath.Join(root, "Show.S01E02.mkv"), []byte("video"), 0600); err != nil {
			t.Fatal(err)
		}
		b := local.NewBrowser([]config.ExternalMount{{Name: "M", Path: root}})
		key := "local-" + base64.RawURLEncoding.EncodeToString([]byte(`{"mount":"M","path":"Show.S01E02.mkv"}`))
		r.GET("/play", lh.LocalPlay(b, nil, f.Fetcher))
		r.GET("/auto/:hash/:file", lh.LocalSubtitlesAutoStatus(b, f.Links, f.Client, f.Fetcher, cfg))
		return playback{r, f, key, "/play?mount=M&path=Show.S01E02.mkv", "/auto/" + key + "/0"}
	}
	s := streamer.NewForTesting()
	h, cleanup := s.SeedActiveForTesting("Show", time.Now())
	t.Cleanup(cleanup)
	r.HEAD("/stream/:hash/:file", handlers.StreamFile(s, nil, handlers.StreamAutoHook{Meta: f.Meta, Fetcher: f.Fetcher}))
	r.GET("/auto/:hash/:file", handlers.SubtitlesAutoStatus(s, f.Meta, f.Links, f.Client, f.Fetcher, cfg))
	key := h.HexString()
	return playback{r, f, key, "/stream/" + key + "/0", "/auto/" + key + "/0"}
}

func (p playback) request(t *testing.T, url string, private bool) {
	t.Helper()
	method := http.MethodGet
	if url == p.play && strings.HasPrefix(url, "/stream") {
		method = http.MethodHead // native players send no private mark
	}
	req := httptest.NewRequest(method, url, nil)
	if private && method == http.MethodGet {
		req.Header.Set("X-JackUI-Incognito", "1")
	}
	rec := httptest.NewRecorder()
	p.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("%s: %d %s", url, rec.Code, rec.Body)
	}
}

func TestPrivateSubtitleHandlers(t *testing.T) {
	for _, tc := range []struct {
		route, reason string
	}{
		{"local play", "wrong_episode"},
		{"local poll", "wrong_language"},
		{"torrent play", "wrong_both"},
		{"torrent poll", "wrong_episode"},
		{"refine", "wrong_episode"},
	} {
		t.Run(tc.route, func(t *testing.T) {
			p := newPlayback(t, strings.HasPrefix(tc.route, "local"), func() {}, tc.reason)
			if tc.route == "refine" {
				if err := p.Links.MarkReady(t.Context(), p.key, 0, "18", "pt", "pt-BR,pt", false, false, "", subtitles.SourceQuery); err != nil {
					t.Fatal(err)
				}
			}
			url := p.poll
			if strings.HasSuffix(tc.route, "play") {
				url = p.play
			}
			p.request(t, url, true)
			p.wantReady(t)
		})
	}
}

func (p playback) wantReady(t *testing.T) {
	t.Helper()
	row := p.Decision(t, p.key)
	if row == nil || row.Status != "ready" || row.FileID != "71" || row.Reason != "" {
		t.Fatalf("want ready 71 without rejection, got %+v", row)
	}
}

func (p playback) wantRejection(t *testing.T) {
	t.Helper()
	if row := p.Decision(t, p.key); row == nil || row.Status != "failed" || row.Reason != "wrong_episode" {
		t.Fatalf("public check lost: %+v", row)
	}
}

func TestPublicSubtitleDemandWins(t *testing.T) {
	for _, tc := range []struct {
		name                                  string
		disk, firstPrivate, poll, bothPrivate bool
	}{
		{"public first", true, false, false, false},
		{"torrent stream alone", false, false, false, true},
		{"private first", true, true, false, false},
		{"public poll", false, true, true, false},
		{"public local poll", true, true, true, false},
		{"private poll", false, true, true, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			started, release := make(chan struct{}, 1), make(chan struct{})
			p := newPlayback(t, tc.disk, func() { started <- struct{}{}; <-release }, "wrong_episode")
			func() {
				defer close(release)
				p.request(t, p.play, tc.firstPrivate)
				select {
				case <-started:
				case <-time.After(5 * time.Second):
					t.Fatal("search never started")
				}
				url := p.play
				if tc.poll {
					url = p.poll
				}
				p.request(t, url, !tc.firstPrivate || tc.bothPrivate)
			}()
			if tc.bothPrivate {
				p.wantReady(t)
				return
			}
			p.wantRejection(t)
		})
	}
}
