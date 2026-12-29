package streamer

import (
	"bytes"
	"context"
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
	"github.com/anacrolix/torrent/tracker"
	trHttp "github.com/anacrolix/torrent/tracker/http"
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
	spec, err := torrent.TorrentSpecFromMagnetUri("magnet:?xt=urn:btih:" + hash.HexString() + "&tr=" + url.QueryEscape(announce))
	if err != nil {
		t.Fatal(err)
	}
	tor, _, err := s.addSpec(spec)
	if err != nil {
		t.Fatal(err)
	}
	s.mu.Lock()
	s.active[hash] = &entry{t: tor}
	s.mu.Unlock()
	return s, hash
}

// outcome waits for the first answer to be recorded: the refusals it left.
func outcome(t *testing.T, s *Streamer, h metainfo.Hash) int {
	t.Helper()
	for end := time.Now().Add(15 * time.Second); time.Now().Before(end); time.Sleep(20 * time.Millisecond) {
		s.refusals.mu.Lock()
		for _, now := range s.refusals.torrents[h].trackers {
			s.refusals.mu.Unlock()
			return now.inARow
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
			if s.TrackerRefused(h, 1) {
				t.Error("one refusal is not enough")
			}
			for range refusalsToReport {
				s.refusals.record(h, endpointOf(srv.URL+"/announce/"+refusalTestKey), errRefused)
			}
			if !s.TrackerRefused(h, 1) {
				t.Error("the torrent's tracker refuses it")
			}
			if err := s.EditTrackers(h, [][]string{{srv.URL + "/announce/another"}}, true); err != nil {
				t.Fatal(err)
			}
			if s.TrackerRefused(h, 1) {
				t.Error("a replaced tracker still counts")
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
	go refuseUDP(pc, func(connect bool) bool { return !connect })
	s, h := announcing(t, "udp://"+pc.LocalAddr().String()+"/announce", pc.LocalAddr().String())
	if got := outcome(t, s, h); got != 1 {
		t.Errorf("refusals = %d, want 1", got)
	}
	// The other two are of the endpoint the real client recorded, not of the URL
	// in the torrent: the client writes udp4:// there.
	s.refusals.mu.Lock()
	var v4 endpoint
	for v4 = range s.refusals.torrents[h].trackers {
	}
	s.refusals.mu.Unlock()
	if s.TrackerRefused(h, 1) {
		t.Error("one refusal is not enough")
	}
	for range refusalsToReport - 1 {
		s.refusals.record(h, v4, errRefused)
	}
	if !s.TrackerRefused(h, 1) {
		t.Error("a UDP tracker that refuses the torrent is not reported")
	}
	v6 := announcersOf("udp://" + pc.LocalAddr().String() + "/announce")[1]
	s.refusals.record(h, v6, errors.New("no route to host"))
	if !s.TrackerRefused(h, 1) {
		t.Error("a family without a route hides the refusal")
	}
	s.refusals.record(h, v6, nil)
	if s.TrackerRefused(h, 1) {
		t.Error("it accepts over IPv6")
	}
	for range refusalsToReport {
		s.refusals.record(h, v6, errRefused)
	}
	s.refusals.record(h, v4, nil)
	if s.TrackerRefused(h, 1) {
		t.Error("it accepts the torrent again")
	}
}

// A UDP tracker that refuses the connection said nothing about the torrent.
func TestAUDPTrackerRefusingTheConnectionIsNoRefusal(t *testing.T) {
	pc, err := net.ListenPacket("udp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer pc.Close()
	go refuseUDP(pc, func(bool) bool { return true })
	cl, err := tracker.NewClient("udp://"+pc.LocalAddr().String(), tracker.NewClientOpts{})
	if err != nil {
		t.Fatal(err)
	}
	defer cl.Close()
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	_, err = cl.Announce(ctx, tracker.AnnounceRequest{}, trHttp.AnnounceOpt{})
	var answer udp.ErrorResponse
	if !errors.As(err, &answer) {
		t.Fatalf("err = %v, want the tracker's answer", err)
	}
	if got := refusalOf(err); got != "" {
		t.Errorf("a refused connection counts as %q", got)
	}
}

// refuseUDP is a BEP 15 tracker that refuses the requests refuse picks and
// connects the rest.
func refuseUDP(pc net.PacketConn, refuse func(connect bool) bool) {
	buf := make([]byte, 2048)
	for {
		n, addr, err := pc.ReadFrom(buf)
		if err != nil {
			return
		}
		if n < 16 {
			continue
		}
		answer := append([]byte{0, 0, 0, 0}, buf[12:16]...)
		if refuse(buf[11] == 0) {
			answer[3] = 3 // error
			answer = append(answer, "unregistered torrent"...)
		} else {
			answer = append(answer, 1, 2, 3, 4, 5, 6, 7, 8)
		}
		_, _ = pc.WriteTo(answer, addr)
	}
}

// The client's records reach no log, whatever the level and wherever the URL is.
func TestAnnounceHandlerWritesNothing(t *testing.T) {
	logs, h := captureSlog(t), metainfo.Hash{1}
	secret := "https://t.example/announce/" + refusalTestKey
	r := refuses(h)
	log := slog.New(announceHandler{refusals: r})
	log.Error("error announcing", announceURLAttr, secret, announceErrAttr, errors.New(secret))
	log.With("trackerUrl", secret).Error("a tracker client's own record")
	one := log.With(announceHashAttr, h.HexString(), announceURLAttr, secret).WithGroup("x")
	one.Error("announcing", "req", secret)
	one.Debug(announcedMessage, "resp", secret, announceErrAttr, errors.New(refusedError+": unregistered "+refusalTestKey))
	if got := logs.String(); got != "" {
		t.Errorf("logged:\n%s", got)
	}
	if n := r.torrents[h].trackers[endpointOf(secret)].inARow; n != 0 {
		t.Errorf("refusals = %d: the words name no subject", n)
	}
	one.Debug(announcedMessage, announceErrAttr, errRefused)
	if n := r.torrents[h].trackers[endpointOf(secret)].inARow; n != 1 {
		t.Errorf("refusals = %d, want 1", n)
	}
}

func refuses(watched ...metainfo.Hash) *trackerRefusals {
	r := &trackerRefusals{}
	r.watch(watched...)
	return r
}

var errRefused = errors.New(refusedError + ": unregistered torrent")

func TestTrackerRefusalsAreReportedOnceWithoutTheTrackersWords(t *testing.T) {
	logs, h := captureSlog(t), metainfo.Hash{1}
	r := refuses(h)
	tracker := endpointOf("https://" + refusalTestKey + ".t.example/announce/" + refusalTestKey)
	for n := 1; n <= refusalsToReport+2; n++ {
		r.record(h, tracker, errors.New(refusedError+`: "Torrent não registrado `+refusalTestKey+`"`))
		if got := r.any(h); got != (n >= refusalsToReport) {
			t.Errorf("after %d refusals: refuses = %v", n, got)
		}
	}
	r.record(h, tracker, nil)
	if r.any(h) {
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
	h, a, b := metainfo.Hash{1}, endpointOf("https://a.example/announce"), endpointOf("https://b.example/announce")
	r := refuses(h)
	failures := []error{
		errors.New("context deadline exceeded"),
		errors.New("response from tracker: 500 Internal Server Error: " + refusedError),
		fmt.Errorf("announce: %w", udp.ErrorResponse{Message: udp.ConnectionIdMissmatchNul}),
		errors.New(refusedError + ": server busy"),
	}
	for range refusalsToReport {
		for _, err := range failures {
			r.record(h, a, err)
		}
	}
	if len(r.torrents[h].trackers) != 0 {
		t.Error("a network, HTTP or connection failure is not a refusal")
	}
	for _, err := range failures { // each ends the row
		r.record(h, a, errRefused)
		r.record(h, a, err)
	}
	if r.any(h) {
		t.Error("refusals with a failure between them are not in a row")
	}
	for range refusalsToReport {
		r.record(h, a, fmt.Errorf("announce: %w", udp.ErrorResponse{Message: "unregistered torrent"}))
	}
	r.record(h, a, failures[0])
	if !r.refused(h, []endpoint{a, b}) {
		t.Error("a failure does not undo an established refusal")
	}
	if r.refused(h, []endpoint{b}) {
		t.Error("only the wanted trackers count")
	}
	r.record(h, b, nil)
	if r.refused(h, []endpoint{a, b}) {
		t.Error("a tracker that accepts the torrent is enough")
	}
}

// Two trackers on one host are judged apart.
func TestTrackerRefusalsPerEndpoint(t *testing.T) {
	h := metainfo.Hash{1}
	r := refuses(h)
	one, two := endpointOf("http://t.example:1/announce"), endpointOf("http://t.example:2/announce")
	for range refusalsToReport - 1 {
		r.record(h, one, errRefused)
		r.record(h, two, errRefused)
	}
	if r.any(h) {
		t.Error("the refusals of two trackers were added up")
	}
}

// The client announces a dropped torrent once more ("stopped").
func TestTrackerRefusalsIgnoreADroppedTorrent(t *testing.T) {
	h, failed, a := metainfo.Hash{1}, metainfo.Hash{2}, endpointOf("http://t.example/announce")
	r := refuses(h, failed)
	for range refusalsToReport {
		r.record(h, a, errRefused)
	}
	r.watch(h) // adding a running torrent again changes nothing
	r.forgetExcept(func(x metainfo.Hash) bool { return x == h })
	if !r.any(h) || len(r.torrents) != 1 {
		t.Errorf("torrents = %v, want the running one only", r.torrents)
	}
	r.forgetExcept(func(x metainfo.Hash) bool { r.watch(x); return false })
	if len(r.torrents) != 1 {
		t.Error("a torrent added during the sweep was forgotten")
	}
	r.forget(h)
	r.record(h, a, errRefused)
	if r.any(h) || r.refused(h, []endpoint{a}) || len(r.torrents) != 0 {
		t.Error("the refusals outlived the torrent")
	}
	var none *trackerRefusals // a Streamer without a client
	none.watch(h)
	none.forget(h)
	none.forgetExcept(func(metainfo.Hash) bool { return false })
	if none.any(h) {
		t.Error("no client, no refusals")
	}
}

func TestRefusalKind(t *testing.T) {
	for reason, want := range map[string]string{
		"Passkey não encontrada. Baixe o .torrent novamente": "unknown passkey",
		"Torrent não registrado neste tracker.":              "unregistered torrent",
		"Unregistered torrent":                               "unregistered torrent",
		"Your client is not allowed":                         "client not allowed",
		"Your account was disabled":                          "account blocked",
		"Too many clients, try later":                        "",
		"Too many requests for this account, not now":        "",
		"Your passkey was used from another address":         "",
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
