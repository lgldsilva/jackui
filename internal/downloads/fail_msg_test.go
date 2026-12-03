package downloads

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/lgldsilva/jackui/internal/streamer"
)

// The row's error text is shown to its owner and pushed to ntfy: a .torrent
// fetch failure must read as the generic message, without the host or the
// resolved address (detail stays in the server log).
func TestLoadTorrentFailure_FetchIsGeneric(t *testing.T) {
	// shape the streamer produces for a refused/failed fetch
	err := wrapFetch("10.0.0.5:9117", errors.New("refusing to fetch from non-public address 10.0.0.5"))
	got := loadTorrentFailure(err)
	if got != "load torrent: failed to fetch .torrent" {
		t.Fatalf("loadTorrentFailure = %q, want the generic fetch message", got)
	}
	if other := loadTorrentFailure(errors.New("timeout waiting for torrent metadata (90s)")); other != "load torrent: timeout waiting for torrent metadata (90s)" {
		t.Fatalf("non-fetch errors keep their detail, got %q", other)
	}
}

func wrapFetch(host string, cause error) error {
	return &fetchErr{host: host, cause: cause}
}

type fetchErr struct {
	host  string
	cause error
}

func (e *fetchErr) Error() string {
	return streamer.ErrTorrentFetch.Error() + " from " + e.host + ": " + e.cause.Error()
}
func (e *fetchErr) Unwrap() []error { return []error{streamer.ErrTorrentFetch, e.cause} }

// When the info_hash fallback also fails, the primary fetch error must stay in
// the chain or the row would fall back to the detailed text.
func Test_dlw_EnsureActiveWithFallback_KeepsFetchErrorInChain(t *testing.T) {
	store := dlwNewStore(t)
	w := dlwNewWorker(t, store, t.TempDir(), "")
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	d := Download{UserID: 1, InfoHash: "badhash", Magnet: "http://127.0.0.1:1/dl/expired.torrent"}
	_, err := w.ensureActiveWithFallback(ctx, &d)
	if !errors.Is(err, streamer.ErrTorrentFetch) {
		t.Fatalf("errors.Is(err, ErrTorrentFetch) = false; err = %v", err)
	}
	if got := loadTorrentFailure(err); strings.Contains(got, "127.0.0.1") {
		t.Fatalf("row text leaks the address: %q", got)
	}
}
