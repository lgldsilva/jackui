package handlers

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/lgldsilva/jackui/internal/auth"
)

func TestLongPlaybackMediaExpiry(t *testing.T) {
	for _, mode := range []string{"hls.js", "Safari", "Range"} {
		t.Run(mode, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				tm := auth.NewTokenManager(make([]byte, 32), time.Minute)
				read := mediaRead(tm, mode)
				old := playbackURL(t, tm, mode)
				time.Sleep(6*time.Hour - 31*time.Minute)
				start := read(old, "0")
				time.Sleep(31 * time.Minute)
				expired := read(old, "5")
				renewed := read(playbackURL(t, tm, mode), "5")
				t.Logf("open=%d expired=%d renewed=%d", start, expired, renewed)
				want := http.StatusOK
				if mode == "Range" {
					want = http.StatusPartialContent
				}
				if start != want || expired != http.StatusUnauthorized || renewed != want {
					t.Fatal("unexpected media response")
				}
			})
		})
	}
}

func playbackURL(t *testing.T, tm *auth.TokenManager, mode string) string {
	t.Helper()
	token, exp, err := tm.SignMedia(&auth.User{ID: 1, Role: auth.RoleUser})
	if err != nil || time.Until(exp) != 6*time.Hour {
		t.Fatalf("media lifetime = %v, err = %v", time.Until(exp), err)
	}
	if mode == "Range" {
		return "/api/stream/film/0?token=" + token
	}
	playlist := string(buildVODPlaylistWithPlayback(7200, token, mode == "Safari", "p1-film"))
	if !strings.Contains(playlist, "#EXT-X-PLAYLIST-TYPE:VOD") || !strings.Contains(playlist, "#EXT-X-ENDLIST") {
		t.Fatal("expected a finite VOD playlist")
	}
	for line := range strings.SplitSeq(playlist, "\n") {
		if strings.HasPrefix(line, "seg_00465.ts?") && strings.Contains(line, "playback=p1-film") &&
			strings.Contains(line, "native_hls=1") == (mode == "Safari") {
			return "/api/stream/hls/film/0/" + line
		}
	}
	t.Fatal("missing segment at 31 minutes")
	return ""
}

func mediaRead(tm *auth.TokenManager, mode string) func(string, string) int {
	router := gin.New()
	router.Use(auth.Required(tm))
	router.GET("/api/stream/*path", func(c *gin.Context) {
		http.ServeContent(c.Writer, c.Request, "film.mp4", time.Time{}, strings.NewReader("0123456789"))
	})
	return func(url, offset string) int {
		req := httptest.NewRequest(http.MethodGet, url, nil)
		if mode == "Range" {
			req.Header.Set("Range", "bytes="+offset+"-")
		}
		w := httptest.NewRecorder()
		router.ServeHTTP(w, req)
		return w.Code
	}
}
