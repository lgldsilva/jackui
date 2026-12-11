package handlers

import (
	"bytes"
	"context"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/gin-gonic/gin"

	"github.com/lgldsilva/jackui/internal/streamer"
	"github.com/lgldsilva/jackui/internal/torrentcap"
)

type zeroReader struct{}

func (zeroReader) Read(p []byte) (int, error) {
	clear(p)
	return len(p), nil
}

// A fetched .torrent over the shared cap is named as such (502: the upstream
// document is too big), never parsed truncated.
func TestParseTorrentResponse_TooLarge(t *testing.T) {
	resp := &http.Response{
		StatusCode: http.StatusOK,
		Body:       io.NopCloser(io.LimitReader(zeroReader{}, torrentcap.MaxBytes+1)),
		Request:    &http.Request{URL: &url.URL{Scheme: "https", Host: "indexer.example"}},
	}
	_, cerr := parseTorrentResponse(context.Background(), resp)
	if cerr == nil || cerr.Code != http.StatusBadGateway || cerr.Message != torrentcap.TooLargeMessage {
		t.Fatalf("convertErr = %+v, want 502 %q", cerr, torrentcap.TooLargeMessage)
	}
}

// The streamer wraps the parse error with %w under ErrTorrentFetch; the add
// handler must still see ErrTooLarge through it and name the limit instead of
// the generic "failed to fetch .torrent".
func TestRespondAddError_TooLargeThroughFetchWrap(t *testing.T) {
	gin.SetMode(gin.TestMode)
	err := fmt.Errorf("%w from %s: parse: %w", streamer.ErrTorrentFetch, "indexer.example", torrentcap.ErrTooLarge)
	w := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(w)
	respondAddError(c, http.StatusInternalServerError, err)
	if w.Code != http.StatusBadGateway || !strings.Contains(w.Body.String(), torrentcap.TooLargeMessage) {
		t.Fatalf("status %d body %s", w.Code, w.Body.String())
	}

	w = httptest.NewRecorder()
	c, _ = gin.CreateTestContext(w)
	respondAddError(c, http.StatusInternalServerError, fmt.Errorf("%w from h: HTTP 404", streamer.ErrTorrentFetch))
	if w.Code != http.StatusBadGateway || !bytes.Contains(w.Body.Bytes(), []byte(streamer.ErrTorrentFetch.Error())) {
		t.Fatalf("plain fetch failure: status %d body %s", w.Code, w.Body.String())
	}
}

// A fetch refused by the full large-parse gate is a 503 the client can retry,
// not the generic fetch failure.
func TestRespondAddError_Busy(t *testing.T) {
	gin.SetMode(gin.TestMode)
	w := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(w)
	respondAddError(c, http.StatusInternalServerError, fmt.Errorf("%w from h: parse: %w", streamer.ErrTorrentFetch, torrentcap.ErrBusy))
	if w.Code != http.StatusServiceUnavailable {
		t.Fatalf("status %d body %s, want 503", w.Code, w.Body.String())
	}
}

// convert answers 503 (retryable) when the large-parse gate stays full.
func TestParseTorrentResponse_Busy(t *testing.T) {
	for range 2 {
		release, err := torrentcap.AcquireLarge(context.Background(), torrentcap.LargeThreshold+1)
		if err != nil {
			t.Fatal(err)
		}
		defer release()
	}
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Millisecond)
	defer cancel()
	resp := &http.Response{
		StatusCode: http.StatusOK,
		Body:       io.NopCloser(io.LimitReader(zeroReader{}, torrentcap.LargeThreshold+1)),
		Request:    &http.Request{URL: &url.URL{Scheme: "https", Host: "indexer.example"}},
	}
	_, cerr := parseTorrentResponse(ctx, resp)
	if cerr == nil || cerr.Code != http.StatusServiceUnavailable {
		t.Fatalf("convertErr = %+v, want 503", cerr)
	}
}
