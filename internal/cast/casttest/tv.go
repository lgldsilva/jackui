// Package casttest simulates a DLNA TV on a loopback address, so no test ever
// talks to a real one. Test scaffolding only.
package casttest

import (
	"context"
	"encoding/xml"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"
)

// TV is a simulated renderer. Set the exported knobs through Do.
type TV struct {
	Location string
	Host     string

	srv *httptest.Server
	mu  sync.Mutex
	st  State
}

// State is the TV's situation and its misbehaviours.
type State struct {
	Transport string // PLAYING, PAUSED_PLAYBACK, STOPPED...
	URI       string
	Metadata  string
	Position  float64
	Duration  float64
	UDN       string
	Actions   []string // every action received, in order

	Speed        float64           // film seconds per real second
	Frozen       bool              // says PLAYING, never advances
	Hangs        bool              // like Frozen, until paused and played
	Off          bool              // answers nothing
	Fault        map[string]int    // action → HTTP status; the action still runs
	Refuse       map[string]bool   // action → fault that does NOT run
	Hang         map[string]bool   // action → no answer until the caller gives up, then runs
	Description  string            // replaces the description
	Reply        map[string]string // action → raw answer
	Described    func()            // runs before each description is answered
	HideURI      bool              // GetPositionInfo says NOT_IMPLEMENTED
	ForgetOnStop bool
	since        time.Time
}

const description = `<?xml version="1.0"?><root xmlns="urn:schemas-upnp-org:device-1-0"><device><friendlyName>TV &amp; sala</friendlyName><UDN>%s</UDN>` +
	`<serviceList><service><serviceType>urn:schemas-upnp-org:service:RenderingControl:1</serviceType><controlURL>/rc</controlURL></service>` +
	`<service><serviceType>urn:schemas-upnp-org:service:AVTransport:1</serviceType><controlURL>/control</controlURL></service></serviceList></device></root>`

// NewTV starts a TV on host, a 127.0.0.0/8 address.
func NewTV(t *testing.T, host string) *TV {
	t.Helper()
	if !strings.HasPrefix(host, "127.") {
		t.Fatalf("a simulated TV lives on loopback, not %s", host)
	}
	ln, err := (&net.ListenConfig{}).Listen(t.Context(), "tcp4", net.JoinHostPort(host, "0"))
	if err != nil {
		t.Fatal(err)
	}
	tv := &TV{Host: host, st: State{Transport: "STOPPED", UDN: "uuid:tv", Duration: 6000, Speed: 100}}
	tv.srv = httptest.NewUnstartedServer(http.HandlerFunc(tv.serve))
	_ = tv.srv.Listener.Close()
	tv.srv.Listener = ln
	tv.srv.Start()
	t.Cleanup(tv.srv.Close)
	tv.Location = tv.srv.URL + "/desc.xml"
	return tv
}

// movedPorts is where Move goes: the range the server searches.
const movedPorts, lastMovedPort = 1300, 2000

// Move takes the TV to another port, as an LG was seen to do.
// Nothing listens at the old one, which stays in Location.
func (tv *TV) Move(t *testing.T) (location string) {
	t.Helper()
	tv.srv.Close()
	for port := movedPorts; port <= lastMovedPort; port++ {
		ln, err := (&net.ListenConfig{}).Listen(t.Context(), "tcp4", net.JoinHostPort(tv.Host, strconv.Itoa(port)))
		if err != nil {
			continue
		}
		tv.srv = httptest.NewUnstartedServer(http.HandlerFunc(tv.serve))
		_ = tv.srv.Listener.Close()
		tv.srv.Listener = ln
		tv.srv.Start()
		t.Cleanup(tv.srv.Close)
		return tv.srv.URL + "/desc.xml"
	}
	t.Fatal("no free port to move the TV to")
	return ""
}

// Do changes the TV under its lock.
func (tv *TV) Do(fn func(s *State)) {
	tv.mu.Lock()
	defer tv.mu.Unlock()
	tv.advance()
	fn(&tv.st)
}

// Now returns a copy of the state.
func (tv *TV) Now() State {
	tv.mu.Lock()
	defer tv.mu.Unlock()
	tv.advance()
	s := tv.st
	s.Actions = append([]string(nil), s.Actions...)
	return s
}

// Count says how many times an action arrived.
func (s State) Count(action string) (n int) {
	for _, a := range s.Actions {
		if a == action {
			n++
		}
	}
	return n
}

func (tv *TV) advance() {
	now := time.Now()
	if tv.st.Transport == "PLAYING" && !tv.st.Frozen {
		tv.st.Position += now.Sub(tv.st.since).Seconds() * tv.st.Speed
		if tv.st.Position >= tv.st.Duration {
			tv.st.stop()
		}
	}
	tv.st.since = now
}

func (s *State) stop() {
	s.Transport, s.Position = "STOPPED", 0
	if s.ForgetOnStop {
		s.URI = ""
	}
}

var actionRe = regexp.MustCompile(`#(\w+)"`)

func (tv *TV) serve(w http.ResponseWriter, r *http.Request) {
	st := tv.Now()
	if st.Off {
		panic(http.ErrAbortHandler)
	}
	if r.Method == http.MethodGet {
		if st.Described != nil {
			st.Described()
		}
		if st.Description != "" {
			_, _ = io.WriteString(w, st.Description)
			return
		}
		_, _ = fmt.Fprintf(w, description, st.UDN)
		return
	}
	body, _ := io.ReadAll(r.Body)
	m := actionRe.FindStringSubmatch(r.Header.Get("SOAPACTION"))
	if m == nil || r.URL.Path != "/control" {
		http.Error(w, "bad call", http.StatusBadRequest)
		return
	}
	action := m[1]
	if st.Hang[action] {
		<-r.Context().Done()
	}
	tv.Do(func(s *State) {
		s.Actions = append(s.Actions, action)
		if !s.Refuse[action] {
			s.run(action, args(body))
		}
	})
	st = tv.Now()
	if code := st.fault(action); code != 0 {
		if code == http.StatusFound {
			w.Header().Set("Location", "/elsewhere")
		}
		http.Error(w, "<s:Fault/>", code)
		return
	}
	if raw, ok := st.Reply[action]; ok {
		_, _ = io.WriteString(w, raw)
		return
	}
	_, _ = io.WriteString(w, `<s:Envelope xmlns:s="http://schemas.xmlsoap.org/soap/envelope/"><s:Body><u:R xmlns:u="x">`+st.answer(action)+`</u:R></s:Body></s:Envelope>`)
}

// fault is the HTTP status the action fails with, 0 when it works.
func (s *State) fault(action string) int {
	if code := s.Fault[action]; code != 0 || !s.Refuse[action] {
		return code
	}
	return http.StatusInternalServerError
}

func (s *State) run(action string, a map[string]string) {
	switch action {
	case "SetAVTransportURI":
		s.URI, s.Metadata, s.Transport, s.Position = a["CurrentURI"], a["CurrentURIMetaData"], "STOPPED", 0
	case "Play":
		if s.Hangs && s.Transport == "PAUSED_PLAYBACK" {
			s.Hangs, s.Frozen = false, false
		}
		s.Frozen = s.Frozen || s.Hangs
		s.Transport = "PLAYING"
	case "Pause":
		s.Transport = "PAUSED_PLAYBACK"
	case "Stop":
		s.stop()
	case "Seek":
		var h, m, sec int
		_, _ = fmt.Sscanf(a["Target"], "%d:%d:%d", &h, &m, &sec)
		s.Position = float64(h*3600 + m*60 + sec)
	}
}

func clock(v float64) string {
	n := int(v)
	return fmt.Sprintf("%d:%02d:%02d.%03d", n/3600, n/60%60, n%60, int(v*1000)%1000)
}

func (s State) answer(action string) string {
	var b strings.Builder
	el := func(name, value string) {
		b.WriteString("<" + name + ">")
		_ = xml.EscapeText(&b, []byte(value))
		b.WriteString("</" + name + ">")
	}
	switch action {
	case "GetTransportInfo":
		el("CurrentTransportState", s.Transport)
	case "GetPositionInfo":
		uri := s.URI
		if s.HideURI {
			uri = "NOT_IMPLEMENTED"
		}
		el("TrackDuration", clock(s.Duration))
		el("TrackURI", uri)
		el("RelTime", clock(s.Position))
	case "GetMediaInfo":
		el("CurrentURI", s.URI)
	}
	return b.String()
}

func args(body []byte) map[string]string {
	out := map[string]string{}
	dec := xml.NewDecoder(strings.NewReader(string(body)))
	name := ""
	for {
		tok, err := dec.Token()
		if err != nil {
			return out
		}
		switch t := tok.(type) {
		case xml.StartElement:
			name = t.Name.Local
		case xml.CharData:
			out[name] += string(t)
		}
	}
}

// Fetch requests a URL from the TV's own address, as the TV would.
func (tv *TV) Fetch(ctx context.Context, method, url, rng string) (*http.Response, error) {
	dialer := &net.Dialer{LocalAddr: &net.TCPAddr{IP: net.ParseIP(tv.Host)}}
	client := &http.Client{Transport: &http.Transport{DialContext: dialer.DialContext, DisableKeepAlives: true}}
	req, err := http.NewRequestWithContext(ctx, method, url, nil)
	if err != nil {
		return nil, err
	}
	if rng != "" {
		req.Header.Set("Range", rng)
	}
	return client.Do(req)
}
