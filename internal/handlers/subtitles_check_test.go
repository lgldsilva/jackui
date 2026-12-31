package handlers

import (
	"net/http/httptest"
	"os"
	"strings"
	"testing"

	"github.com/gin-gonic/gin"
	"github.com/lgldsilva/jackui/internal/subtitles"
)

func TestSubtitleCheckCacheOnly(t *testing.T) {
	client := subtitles.New("", "", "", t.TempDir())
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
		{`{"id":"11","video":"S01E01","language":"en","episode":3}`, 200, `"video":"other"`},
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
}
