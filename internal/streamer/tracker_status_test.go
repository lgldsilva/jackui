package streamer

import (
	"bytes"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/anacrolix/torrent"
	"github.com/anacrolix/torrent/bencode"
	"github.com/anacrolix/torrent/metainfo"
	"github.com/anacrolix/torrent/tracker/udp"
)

const refusalTestKey = "0123456789abcdef0123456789abcdef"

func captureSlog(t *testing.T) *syncBuffer {
	t.Helper()
	logs, old := &syncBuffer{}, slog.Default()
	slog.SetDefault(slog.New(slog.NewTextHandler(logs, nil)))
	t.Cleanup(func() { slog.SetDefault(old) })
	return logs
}

// announcing adds a torrent of one tracker to a real client.
func announcing(t *testing.T, announce, trusted string) (*Streamer, metainfo.Hash) {
	t.Helper()
	s, err := newTestStreamer(t, Config{DataDir: t.TempDir(), TrustedFetchAddrs: []string{trusted}})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { s.Close() })
	s.SetSeedTrackers([]string{"127.0.0.1"})
	hash := metainfo.NewHashFromHex(strings.Repeat("ab", 20))
	s.mu.Lock() // before the first announce, whose outcome would be ignored
	s.active[hash] = &entry{}
	s.mu.Unlock()
	spec, err := torrent.TorrentSpecFromMagnetUri("magnet:?xt=urn:btih:" + hash.HexString() + "&tr=" + url.QueryEscape(announce))
	if err != nil {
		t.Fatal(err)
	}
	tor, _, err := s.addSpec(spec)
	if err != nil {
		t.Fatal(err)
	}
	s.mu.Lock()
	s.active[hash].t = tor
	s.mu.Unlock()
	return s, hash
}

// outcome waits for the first answer to be recorded: the refusals it left.
func outcome(t *testing.T, s *Streamer, h metainfo.Hash) int {
	t.Helper()
	for end := time.Now().Add(15 * time.Second); time.Now().Before(end); time.Sleep(20 * time.Millisecond) {
		s.refusals.mu.Lock()
		for _, n := range s.refusals.counts[h] {
			s.refusals.mu.Unlock()
			return n
		}
		s.refusals.mu.Unlock()
	}
	t.Fatal("no announce outcome was recorded")
	return 0
}

// A real client against real trackers: the torrent library has no API for the
// outcome of an announce, so this is what notices it renaming its records.
func TestTrackerRefusalOfARealClient(t *testing.T) {
	for name, tc := range map[string]struct {
		answer map[string]any
		want   int
	}{
		"refused":  {map[string]any{"failure reason": "Torrent não registrado neste tracker. " + refusalTestKey}, 1},
		"accepted": {map[string]any{"interval": 1800, "peers": ""}, 0},
	} {
		t.Run(name, func(t *testing.T) {
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
				_ = bencode.NewEncoder(w).Encode(tc.answer)
			}))
			defer srv.Close()
			s, h := announcing(t, srv.URL+"/announce/"+refusalTestKey, strings.TrimPrefix(srv.URL, "http://"))
			if got := outcome(t, s, h); got != tc.want {
				t.Errorf("refusals = %d, want %d", got, tc.want)
			}
			if s.TrackerRefused(h) {
				t.Error("one refusal is not enough")
			}
		})
	}
}

func TestTrackerRefusalOfAUDPTracker(t *testing.T) {
	pc, err := net.ListenPacket("udp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer pc.Close()
	go refuseUDP(pc)
	s, h := announcing(t, "udp://"+pc.LocalAddr().String()+"/announce", pc.LocalAddr().String())
	if got := outcome(t, s, h); got != 1 {
		t.Errorf("refusals = %d, want 1", got)
	}
}

// refuseUDP is a BEP 15 tracker that connects everybody and refuses every
// announce.
func refuseUDP(pc net.PacketConn) {
	buf := make([]byte, 2048)
	for {
		n, addr, err := pc.ReadFrom(buf)
		if err != nil {
			return
		}
		if n < 16 {
			continue
		}
		transaction := buf[12:16]
		answer := append([]byte{0, 0, 0, 0}, transaction...)
		if buf[11] == 0 { // connect
			answer = append(answer, 1, 2, 3, 4, 5, 6, 7, 8)
		} else {
			answer[3] = 3 // error
			answer = append(answer, "unregistered torrent"...)
		}
		_, _ = pc.WriteTo(answer, addr)
	}
}

func refuses(active bool) *trackerRefusals {
	return &trackerRefusals{active: func(metainfo.Hash) bool { return active }}
}

func every(string) bool { return true }

func TestTrackerRefusalsAreReportedOnceWithoutTheTrackersWords(t *testing.T) {
	logs := captureSlog(t)
	r, h := refuses(true), metainfo.Hash{1}
	tracker := endpointOf("https://" + refusalTestKey + ".t.example/announce/" + refusalTestKey)
	for n := 1; n <= refusalsToReport+2; n++ {
		r.record(h, tracker, errors.New(refusedError+`: "Torrent não registrado `+refusalTestKey+`"`))
		if got := r.refused(h, every); got != (n >= refusalsToReport) {
			t.Errorf("after %d refusals: refused = %v", n, got)
		}
	}
	r.record(h, tracker, nil)
	if r.refused(h, every) {
		t.Error("an accepted announce clears the refusals")
	}
	out := logs.String()
	if strings.Count(out, "refuses the torrent") != 1 || strings.Count(out, "accepts the torrent again") != 1 || !strings.Contains(out, "unregistered torrent") {
		t.Errorf("want one classified warning and one recovery:\n%s", out)
	}
	if strings.Contains(out, refusalTestKey) || strings.Contains(out, "registrado") || strings.Contains(out, "t.example") {
		t.Errorf("the tracker's URL or words were logged:\n%s", out)
	}
}

func TestTrackerRefusalsCountOnlyTheTrackersOwnAnswer(t *testing.T) {
	r, h, a := refuses(true), metainfo.Hash{1}, endpointOf("https://a.example/announce")
	for range refusalsToReport {
		r.record(h, a, errors.New("context deadline exceeded"))
		r.record(h, a, errors.New("response from tracker: 500 Internal Server Error: "+refusedError))
		r.record(h, a, fmt.Errorf("announce: %w", udp.ErrorResponse{Message: udp.ConnectionIdMissmatchNul}))
	}
	if r.refused(h, every) || len(r.counts) != 0 {
		t.Error("a network, HTTP or connection failure is not a refusal")
	}
	for range refusalsToReport {
		r.record(h, a, fmt.Errorf("announce: %w", udp.ErrorResponse{Message: "unregistered"}))
	}
	if !r.refused(h, every) || r.refused(h, func(host string) bool { return host == "b.example" }) {
		t.Error("only the wanted trackers count")
	}
	r.record(h, endpointOf("https://b.example/announce"), nil)
	if r.refused(h, every) {
		t.Error("a tracker that accepts the torrent is enough")
	}
}

// Two trackers on one host are judged apart.
func TestTrackerRefusalsPerEndpoint(t *testing.T) {
	r, h, refusal := refuses(true), metainfo.Hash{1}, errors.New(refusedError)
	one, two := endpointOf("http://t.example:1/announce"), endpointOf("http://t.example:2/announce")
	for range refusalsToReport - 1 {
		r.record(h, one, refusal)
		r.record(h, two, refusal)
	}
	if r.refused(h, every) {
		t.Error("the refusals of two trackers were added up")
	}
	r.record(h, one, refusal)
	r.record(h, two, refusal)
	if !r.refused(h, every) {
		t.Error("both refuse the torrent")
	}
}

// The client announces a dropped torrent once more ("stopped").
func TestTrackerRefusalsIgnoreADroppedTorrent(t *testing.T) {
	r, h := refuses(false), metainfo.Hash{1}
	r.record(h, endpointOf("http://t.example/announce"), errors.New(refusedError))
	if len(r.counts) != 0 {
		t.Error("the outcome of a dropped torrent was kept")
	}
	r = refuses(true)
	for range refusalsToReport {
		r.record(h, endpointOf("http://t.example/announce"), errors.New(refusedError))
	}
	r.forget(h)
	if r.refused(h, every) || len(r.counts) != 0 {
		t.Error("the refusals outlived the torrent")
	}
	var none *trackerRefusals // a Streamer without a client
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
