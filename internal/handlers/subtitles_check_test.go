package handlers

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/anacrolix/torrent/metainfo"
	"github.com/gin-gonic/gin"
	"github.com/lgldsilva/jackui/internal/middleware"
	"github.com/lgldsilva/jackui/internal/subtitles"
)

type refusingTransport struct {
	calls atomic.Int32
}

func (r *refusingTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	r.calls.Add(1)
	return nil, fmt.Errorf("unexpected outbound HTTP call: %s %s", req.Method, req.URL)
}

func TestSubtitleCheckCacheOnly(t *testing.T) {
	client := subtitles.New("test-api-key", "test-user", "test-pass", t.TempDir())
	if !client.Enabled() {
		t.Fatal("expected enabled client")
	}
	transport := &refusingTransport{}
	client.SetTransport(transport)
	text := "WEBVTT\n\n00:01.000 --> 00:03.000\nWe have the last copy of your book in our shop."
	if err := os.WriteFile(client.CachePath("11"), []byte(text), 0600); err != nil {
		t.Fatal(err)
	}
	handler := SubtitlesCheck(client)
	for _, tc := range []struct {
		body     string
		status   int
		contains string
	}{
		{`{"id":"11","video":"S01E01","language":"pt"}`, 200, `"language":"no"`},
		{`{"id":"11","video":"S01E01","language":"en","episode":3}`, 200, `"video":"unknown"`},
		{`{"id":"11","video":"S01E01","language":"en","fileName":"Show.S01E03.srt"}`, 200, `"video":"other"`},
		{`{"id":"11","video":"S01E01","language":"en","duration":800}`, 200, `"video":"suspect"`},
		{`{"id":"12","episode":2,"video":"S01E01"}`, 200, `"video":"unknown"`},
		{`{"id":"../11","language":"pt"}`, 200, `"language":"unknown"`},
		{`{"text":"00:00.000 --> 00:12.000\nYo no puedo ver el cielo desde la ventana de mi casa.","language":"es"}`, 200, `"language":"yes"`},
		{`{"text":"` + strings.Repeat("x", subtitles.MaxCheckBytes+1) + `"}`, 400, "error"},
		{`{`, 400, "error"},
	} {
		rec := httptest.NewRecorder()
		ctx, _ := gin.CreateTestContext(rec)
		ctx.Request = httptest.NewRequest("POST", "/api/subtitles/check", strings.NewReader(tc.body))
		handler(ctx)
		if rec.Code != tc.status || !strings.Contains(rec.Body.String(), tc.contains) {
			t.Errorf("got %d %s, want %d %s", rec.Code, rec.Body, tc.status, tc.contains)
		}
	}
	if calls := transport.calls.Load(); calls != 0 {
		t.Fatalf("expected 0 outbound HTTP calls on cache check, got %d", calls)
	}
	if _, err := client.Download("12"); err == nil || transport.calls.Load() != 1 {
		t.Fatalf("expected refusing transport to intercept Download fallback, err=%v calls=%d", err, transport.calls.Load())
	}
}

func TestPrivateSubtitleCheck(t *testing.T) {
	r := gin.New()
	r.Use(middleware.Incognito())
	r.POST("/check", SubtitlesCheck(nil))
	body := `{"video":"Show.S01E02","fileName":"Show.S01E03.srt","language":"es","text":"00:00.000 --> 00:12.000\nYo no puedo ver el cielo desde la ventana de mi casa."}`
	for url, want := range map[string]string{
		"/check":             `{"language":"yes","video":"other"}`,
		"/check?incognito=1": `{"language":"unknown","video":"unknown"}`,
	} {
		rec := httptest.NewRecorder()
		r.ServeHTTP(rec, httptest.NewRequest("POST", url, strings.NewReader(body)))
		if rec.Code != 200 || rec.Body.String() != want {
			t.Fatalf("%s: %d %s, want %s", url, rec.Code, rec.Body, want)
		}
	}
}

// A playlist is a file the user keeps: it must not tell that the title was
// opened in private.
func TestPlaylistNeverTellsPrivatePlayback(t *testing.T) {
	r := gin.New()
	r.Use(middleware.Incognito())
	r.GET("/", func(c *gin.Context) {
		c.String(200, buildStreamURL(c, metainfo.Hash{}, 0))
	})
	rec := httptest.NewRecorder()
	r.ServeHTTP(rec, httptest.NewRequest("GET", "/?incognito=1&token=media", nil))
	if strings.Contains(rec.Body.String(), "incognito") || !strings.Contains(rec.Body.String(), "token=media") {
		t.Fatal(rec.Body.String())
	}
}
