package nodestatus

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"
)

type fakeEngine struct {
	nodes  int
	dht    bool
	listen int
	last   time.Time
}

func (e fakeEngine) DHTNodes() (int, bool)      { return e.nodes, e.dht }
func (e fakeEngine) ListenPort() int            { return e.listen }
func (e fakeEngine) LastInboundPeer() time.Time { return e.last }

func gluetunAt(t *testing.T, body string) string {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { _, _ = w.Write([]byte(body)) }))
	t.Cleanup(srv.Close)
	return srv.URL
}

func TestStatusReportsWhatIsKnown(t *testing.T) {
	s := New(fakeEngine{nodes: 0, dht: true}, t.TempDir(), "").Status()
	if s.FreeBytes == nil || *s.FreeBytes <= 0 {
		t.Errorf("free = %v, want the figure of the disk", s.FreeBytes)
	}
	if s.DHTNodes == nil || *s.DHTNodes != 0 {
		t.Errorf("dht = %v: an empty table is a known zero", s.DHTNodes)
	}
}

func TestUnknownIsNullNeverZero(t *testing.T) {
	raw, err := json.Marshal(New(fakeEngine{}, "", "").Status())
	if err != nil {
		t.Fatal(err)
	}
	if want := `{"freeBytes":null,"dhtNodes":null,"port":"unknown"}`; string(raw) != want {
		t.Fatalf("got %s, want %s", raw, want)
	}
}

func TestPortNeedsEvidence(t *testing.T) {
	recent, old := time.Now().Add(-time.Minute), time.Now().Add(-inboundProof-time.Minute)
	matching, noPort := gluetunAt(t, `{"port":4000}`), gluetunAt(t, `{"port":0}`)
	for name, tc := range map[string]struct {
		vpn  string
		last time.Time
		want PortState
	}{
		"nothing seen":                     {want: PortUnknown},
		"a peer came in":                   {last: recent, want: PortReachable},
		"a peer came in long ago":          {last: old, want: PortUnknown},
		"the VPN port alone":               {vpn: matching, want: PortUnknown},
		"the VPN port and a peer":          {vpn: matching, last: recent, want: PortReachable},
		"the VPN forwards nothing yet":     {vpn: noPort, want: PortUnknown},
		"the VPN control server is absent": {vpn: "http://127.0.0.1:1", want: PortUnknown},
		"another port, even after a peer":  {vpn: gluetunAt(t, `{"port":4001}`), last: recent, want: PortUnreachable},
	} {
		p := New(fakeEngine{listen: 4000, last: tc.last}, "", tc.vpn)
		if got := p.Status().Port; got != tc.want {
			t.Errorf("%s: port = %s, want %s", name, got, tc.want)
		}
	}
}

func TestReadingAnswersFromMemory(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		var loads int64
		r := &reading{ttl: 10 * time.Second, load: func() (int64, bool) { loads++; return loads, true }}
		for range 3 {
			if v, ok := r.get(); v != 1 || !ok {
				t.Fatalf("got %d %v, want the first value kept", v, ok)
			}
		}
		time.Sleep(11 * time.Second)
		if v, _ := r.get(); v != 2 {
			t.Fatalf("got %d, want a refresh after the ttl", v)
		}
	})
}

func TestHungSourceNeverBlocks(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		var hang atomic.Bool
		var loads atomic.Int64
		release := make(chan struct{})
		r := &reading{ttl: time.Second, load: func() (int64, bool) {
			loads.Add(1)
			if hang.Load() {
				<-release
			}
			return 7, true
		}}
		r.get()
		hang.Store(true)
		time.Sleep(2 * time.Second)
		for i := range 3 {
			start := time.Now()
			if v, ok := r.get(); v != 7 || !ok {
				t.Fatalf("call %d: got %d %v, want the recent value", i, v, ok)
			}
			if waited := time.Since(start); waited > maxWait {
				t.Fatalf("call %d waited %s", i, waited)
			}
		}
		time.Sleep(staleFor)
		if v, ok := r.get(); ok {
			t.Fatalf("got %d: an old value must become unknown", v)
		}
		if n := loads.Load(); n != 2 {
			t.Fatalf("%d loads, want one hung refresh at most", n)
		}
		close(release)
		synctest.Wait()
		if v, ok := r.get(); v != 7 || !ok {
			t.Fatalf("got %d %v, want the value back once the source answers", v, ok)
		}
	})
}
