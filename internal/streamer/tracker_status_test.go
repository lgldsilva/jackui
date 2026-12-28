package streamer

import (
	"bytes"
	"errors"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/anacrolix/torrent"
	"github.com/anacrolix/torrent/bencode"
	"github.com/anacrolix/torrent/metainfo"
)

// A real client against a real HTTP tracker: the torrent library has no API for
// the outcome of an announce, so this is what notices it renaming its records.
func TestTrackerRefusal(t *testing.T) {
	const key = "0123456789abcdef0123456789abcdef"
	var logs syncBuffer
	old := slog.Default()
	slog.SetDefault(slog.New(slog.NewTextHandler(&logs, nil)))
	t.Cleanup(func() { slog.SetDefault(old) })

	var accept atomic.Bool
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		answer := map[string]any{"failure reason": "Torrent não registrado neste tracker. " + key}
		if accept.Load() {
			answer = map[string]any{"interval": 1800, "peers": ""}
		}
		_ = bencode.NewEncoder(w).Encode(answer)
	}))
	defer srv.Close()
	addr := strings.TrimPrefix(srv.URL, "http://")
	s, err := newTestStreamer(t, Config{DataDir: t.TempDir(), TrustedFetchAddrs: []string{addr}})
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	s.SetSeedTrackers([]string{"127.0.0.1"})
	hash := metainfo.NewHashFromHex(strings.Repeat("ab", 20))
	tor, _, err := s.addSpec(magnetSpec(t, "magnet:?xt=urn:btih:"+hash.HexString()+"&tr="+url.QueryEscape(srv.URL+"/announce/"+key)))
	if err != nil {
		t.Fatal(err)
	}
	s.mu.Lock()
	s.active[hash] = &entry{t: tor}
	s.mu.Unlock()

	count := func() (n int, known bool) {
		s.refusals.mu.Lock()
		defer s.refusals.mu.Unlock()
		n, known = s.refusals.counts[hash]["127.0.0.1"]
		return
	}
	waitFor(t, func() bool { n, _ := count(); return n == 1 })
	if s.TrackerRefused(hash) {
		t.Error("one refusal is not enough")
	}
	refusal := errors.New(refusedError + `: "Torrent não registrado neste tracker. ` + key + `"`)
	for range refusalsToReport {
		s.refusals.record(hash, "127.0.0.1", refusal)
	}
	if !s.TrackerRefused(hash) {
		t.Error("a tracker that keeps refusing must be reported")
	}
	out := logs.String()
	if strings.Count(out, "tracker refuses the torrent") != 1 || !strings.Contains(out, "unregistered torrent") {
		t.Errorf("want one classified warning:\n%s", out)
	}
	if strings.Contains(out, key) || strings.Contains(out, "registrado") {
		t.Errorf("the tracker's own words were logged:\n%s", out)
	}
	// The library retries a refused announce after a minute; a second torrent
	// shows an accepted one now.
	accept.Store(true)
	other := metainfo.NewHashFromHex(strings.Repeat("cd", 20))
	if _, _, err := s.addSpec(magnetSpec(t, "magnet:?xt=urn:btih:"+other.HexString()+"&tr="+url.QueryEscape(srv.URL+"/announce/"+key))); err != nil {
		t.Fatal(err)
	}
	waitFor(t, func() bool {
		s.refusals.mu.Lock()
		defer s.refusals.mu.Unlock()
		n, ok := s.refusals.counts[other]["127.0.0.1"]
		return ok && n == 0
	})
	s.refusals.record(hash, "127.0.0.1", nil)
	if s.TrackerRefused(hash) {
		t.Error("an accepted announce clears the refusal")
	}
	s.mu.Lock()
	delete(s.active, hash)
	s.mu.Unlock()
	if s.TrackerRefused(hash) {
		t.Error("a torrent that is not running is not refused")
	}
	if _, known := count(); known {
		t.Error("a dropped torrent's refusals were kept")
	}
}

func TestTrackerRefusalsCountOnlyTheTrackersOwnAnswer(t *testing.T) {
	r, h := &trackerRefusals{}, metainfo.Hash{1}
	every := func(string) bool { return true }
	for range 5 {
		r.record(h, "a.example", errors.New("context deadline exceeded"))
		r.record(h, "a.example", errors.New("response from tracker: 500 Internal Server Error: "+refusedError))
	}
	if r.refused(h, every) || len(r.counts) != 0 {
		t.Error("a network or HTTP failure is not a refusal")
	}
	for range refusalsToReport {
		r.record(h, "a.example", errors.New(refusedError+": x"))
	}
	if !r.refused(h, every) || r.refused(h, func(host string) bool { return host == "b.example" }) {
		t.Error("only the wanted trackers count")
	}
	r.record(h, "b.example", nil)
	if r.refused(h, every) {
		t.Error("a tracker that accepts the torrent is enough")
	}
	var none *trackerRefusals
	none.forget(h)
	if none.refused(h, every) {
		t.Error("no client, no refusals")
	}
}

func TestRefusalKind(t *testing.T) {
	for reason, want := range map[string]string{
		"Passkey não encontrada. Baixe o .torrent novamente": "unknown passkey",
		"Torrent não registrado neste tracker.":              "unregistered torrent",
		"Unregistered torrent":                               "unregistered torrent",
		"Your client is not allowed":                         "client not allowed",
		"ab-cd-ef secret":                                    "other",
	} {
		if got := refusalKind(reason); got != want {
			t.Errorf("%q = %q, want %q", reason, got, want)
		}
	}
}

func waitFor(t *testing.T, ok func() bool) {
	t.Helper()
	for end := time.Now().Add(15 * time.Second); time.Now().Before(end); time.Sleep(20 * time.Millisecond) {
		if ok() {
			return
		}
	}
	t.Fatal("timed out")
}

func magnetSpec(t *testing.T, magnet string) *torrent.TorrentSpec {
	t.Helper()
	spec, err := torrent.TorrentSpecFromMagnetUri(magnet)
	if err != nil {
		t.Fatal(err)
	}
	return spec
}

// syncBuffer is a log sink the client's goroutines may write to.
type syncBuffer struct {
	mu sync.Mutex
	b  bytes.Buffer
}

func (b *syncBuffer) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.b.Write(p)
}

func (b *syncBuffer) String() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.b.String()
}
