package streamer

import (
	"context"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"testing"

	"github.com/lgldsilva/jackui/internal/torrentcap"
)

type zeroBody struct{}

func (zeroBody) Read(p []byte) (int, error) {
	clear(p)
	return len(p), nil
}

// An indexer .torrent above the shared cap fails as ErrTooLarge (still under
// ErrTorrentFetch), not as a parse error on a truncated document.
func TestFetchTorrentURL_TooLarge(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = io.Copy(w, io.LimitReader(zeroBody{}, torrentcap.MaxBytes+1))
	}))
	defer srv.Close()
	u, _ := url.Parse(srv.URL)

	s := NewForTesting()
	s.cfg.TrustedFetchAddrs = []string{u.Host}
	_, err := s.fetchTorrentURL(context.Background(), srv.URL+"/dl")
	if !errors.Is(err, torrentcap.ErrTooLarge) || !errors.Is(err, ErrTorrentFetch) {
		t.Fatalf("err = %v, want ErrTooLarge under ErrTorrentFetch", err)
	}
}
