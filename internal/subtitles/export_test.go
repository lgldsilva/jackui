package subtitles

import (
	"net/http"
	"os"
	"testing"
)

// Exercise real HTTP handlers from subtitles_test with the pipeline's SQL fake.
type HandlerFixture struct {
	Fetcher *AutoFetcher
	Client  *Client
	Links   *LinksStore
	Meta    TorrentMeta
	f       *pipeFixture
}

func NewHandlerFixture(t *testing.T, hold func(), reason string) HandlerFixture {
	t.Helper()
	file := "Show.S01E03.pt.srt"
	if reason == "wrong_language" {
		file = "Show.S01E02.pt.srt"
	}
	f := newPipeFixture(t, func(w http.ResponseWriter, _ *http.Request) {
		hold()
		writeJSON(w, searchPayload("pt", 71, file))
	})
	if reason != "wrong_episode" {
		text := "WEBVTT\n\n00:01.000 --> 00:04.000\nWe have to go and you are the only one with a boat."
		if err := os.WriteFile(f.c.CachePath("71"), []byte(text), 0600); err != nil {
			t.Fatal(err)
		}
	}
	f.meta.complete = true
	return HandlerFixture{f.a, f.c, f.links, f.meta, f}
}

func (h HandlerFixture) Decision(t *testing.T, key string) *SubtitleLink {
	t.Helper()
	waitIdle(t, h.Fetcher)
	if _, searches := h.f.server.totals(); searches != 1 || len(h.f.fdb.recordedExecs()) != 2 {
		t.Fatalf("searches=%d writes=%v, want one search and two writes", searches, h.f.fdb.recordedExecs())
	}
	return h.f.fdb.snapshot(key, 0)
}
