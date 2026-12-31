package cast

import (
	"errors"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"strings"
	"testing"

	"github.com/lgldsilva/jackui/internal/cast/casttest"
)

func loopbackClient() *Client {
	return NewClient(netip.MustParsePrefix("127.0.0.0/8"), netip.MustParseAddr("127.0.0.1"))
}

func TestTargetsAreConfined(t *testing.T) {
	c := NewClient(netip.MustParsePrefix("192.0.2.0/24"), netip.MustParseAddr("192.0.2.1"))
	for _, bad := range []string{
		"", "://", "ftp://192.0.2.5/x", "https://192.0.2.5/x", "http://user@192.0.2.5/x", "http://192.0.2.5/x#f",
		"http://tv.local/x", "http://localhost/x", "http://127.0.0.1/x", "http://192.0.3.5/x", "http://[::ffff:192.0.2.5]/x",
		"http://169.254.169.254/latest", "http://192.0.2.1:8989/api", "http://192.0.2.5/" + strings.Repeat("a", maxLocationSize),
	} {
		if _, err := c.Host(bad); !errors.Is(err, ErrAddress) {
			t.Errorf("%.60q accepted", bad)
		}
		if _, err := c.Describe(t.Context(), bad); !errors.Is(err, ErrAddress) {
			t.Errorf("%.60q described", bad)
		}
		if _, err := c.call(t.Context(), bad, "Play"); !errors.Is(err, ErrAddress) {
			t.Errorf("%.60q commanded", bad)
		}
	}
	if host, err := c.Host(" http://192.0.2.5:1724/desc.xml "); err != nil || host != "192.0.2.5" {
		t.Fatalf("good address: %q %v", host, err)
	}
}

// The check is repeated where the connection is made.
func TestDialerRefusesOutsideTheNetwork(t *testing.T) {
	c := NewClient(netip.MustParsePrefix("192.0.2.0/24"), netip.Addr{})
	req := httptest.NewRequest(http.MethodGet, "http://127.0.0.1:1/", nil)
	req.RequestURI = ""
	if _, err := c.do(req); !errors.Is(err, ErrAddress) || delivered(err) {
		t.Fatalf("dialed: %v", err)
	}
}

func TestDescribe(t *testing.T) {
	tv := casttest.NewTV(t, "127.0.0.2")
	c := loopbackClient()
	ep, err := c.Describe(t.Context(), tv.Location)
	if err != nil || ep.Name != "TV & sala" || ep.UDN != "uuid:tv" || !strings.HasSuffix(ep.ControlURL, "/control") {
		t.Fatalf("%+v %v", ep, err)
	}
	service := func(control string) string {
		return `<serviceList><service><serviceType>urn:schemas-upnp-org:service:AVTransport:1</serviceType><controlURL>` + control + `</controlURL></service></serviceList>`
	}
	nested := `<root><URLBase>http://127.0.0.2:9/base/</URLBase><device><friendlyName>caixa</friendlyName><UDN>u0</UDN><deviceList><device><UDN>u1</UDN>` + service("ctl") + `</device></deviceList></device></root>`
	tv.Do(func(s *casttest.State) { s.Description = nested })
	if ep, err = c.Describe(t.Context(), tv.Location); err != nil || ep.UDN != "u1" || ep.ControlURL != "http://127.0.0.2:9/base/ctl" {
		t.Fatalf("embedded renderer: %+v %v", ep, err)
	}
	for name, d := range map[string]struct {
		doc  string
		want error
	}{
		"not XML":              {"hello <", ErrNotRenderer},
		"no renderer":          {`<root><device><UDN>u</UDN></device></root>`, ErrNotRenderer},
		"no identity":          {`<root><device>` + service("/c") + `</device></root>`, ErrNotRenderer},
		"bad control":          {`<root><device><UDN>u</UDN>` + service("http://[bad") + `</device></root>`, ErrNotRenderer},
		"control on another":   {`<root><device><UDN>u</UDN>` + service("http://127.0.0.3/c") + `</device></root>`, ErrAddress},
		"control on this host": {`<root><device><UDN>u</UDN>` + service("http://127.0.0.1/c") + `</device></root>`, ErrAddress},
		"deep":                 {strings.Repeat("<a>", maxXMLDepth+1), ErrNotRenderer},
		"huge":                 {`<root>` + strings.Repeat(" ", maxXMLBytes) + `</root>`, ErrUnreachable},
	} {
		tv.Do(func(s *casttest.State) { s.Description = d.doc })
		if _, err := c.Describe(t.Context(), tv.Location); !errors.Is(err, d.want) {
			t.Errorf("%s: %v", name, err)
		}
	}
}

func TestRedirectIsNotFollowed(t *testing.T) {
	tv := casttest.NewTV(t, "127.0.0.2")
	tv.Do(func(s *casttest.State) { s.Fault = map[string]int{"Play": http.StatusFound} })
	var f fault
	_, err := loopbackClient().call(t.Context(), strings.Replace(tv.Location, "desc.xml", "control", 1), "Play")
	if !errors.As(err, &f) || f.status != http.StatusFound || !strings.Contains(err.Error(), "302") {
		t.Fatalf("redirect: %v", err)
	}
}

func TestAnswersThatAreNotXML(t *testing.T) {
	tv := casttest.NewTV(t, "127.0.0.2")
	control := strings.Replace(tv.Location, "desc.xml", "control", 1)
	for _, action := range []string{"GetTransportInfo", "GetPositionInfo"} {
		tv.Do(func(s *casttest.State) { s.Reply = map[string]string{action: "<a><b></a>"} })
		if _, err := loopbackClient().read(t.Context(), control); err == nil {
			t.Errorf("%s: broken answer accepted", action)
		}
	}
}

func TestReadFallsBackToMediaInfo(t *testing.T) {
	tv := casttest.NewTV(t, "127.0.0.2")
	control := strings.Replace(tv.Location, "desc.xml", "control", 1)
	tv.Do(func(s *casttest.State) { s.HideURI, s.URI = true, "http://a/b?c&d" })
	r, err := loopbackClient().read(t.Context(), control)
	if err != nil || r.uri != "http://a/b?c&d" || !r.idle() {
		t.Fatalf("%+v %v", r, err)
	}
	tv.Do(func(s *casttest.State) { s.URI = notImplemented })
	if r, _ = loopbackClient().read(t.Context(), control); r.uri != "" {
		t.Fatalf("%+v", r)
	}
}

func TestDelivered(t *testing.T) {
	if delivered(nil) {
		t.Fatal("success is conclusive")
	}
	if !delivered(fault{status: 500}) || !delivered(errors.New("timeout")) {
		t.Fatal("an error answer or a timeout may have been obeyed")
	}
	_, err := loopbackClient().call(t.Context(), "http://127.0.0.9:1/c", "Play")
	if err == nil || delivered(err) {
		t.Fatalf("refused connection: %v", err)
	}
}

func TestClock(t *testing.T) {
	for in, want := range map[string]float64{"1:02:03": 3723, "00:00:01.500": 1.5, "": 0, notImplemented: 0, "1:2": 0, "-1:00:00": 0, "a:00:00": 0, "0:b:0": 0, "0:0:c": 0} {
		if got := parseClock(in); got != want {
			t.Errorf("parseClock(%q) = %v", in, got)
		}
	}
	for in, want := range map[float64]string{0: "00:00:00", -4: "00:00:00", 3723.9: "01:02:03", 360000: "100:00:00"} {
		if got := formatClock(in); got != want {
			t.Errorf("formatClock(%v) = %q", in, got)
		}
	}
	for s := range 90000 {
		if s%37 == 0 && parseClock(formatClock(float64(s))) != float64(s) {
			t.Fatalf("round trip of %d", s)
		}
	}
}

func TestToSRT(t *testing.T) {
	vtt := "\xef\xbb\xbfWEBVTT\r\nKind: captions\r\n\r\nNOTE oi\r\n\r\nid-1\r\n00:01.000 --> 00:02.500 line:90%\r\n<c.amarelo>Olá</c> <i>você</i>\r\nlinha 2\r\n\r\n1:00:00.000 --> 1:00:01.000\r\n<00:00:01.000>fim\r\n\r\n00:03.000 --> 00:04.000\r\n<c></c>\r\n"
	want := "1\n00:00:01,000 --> 00:00:02,500\nOlá <i>você</i>\nlinha 2\n\n2\n01:00:00,000 --> 01:00:01,000\nfim\n\n"
	if got := string(ToSRT([]byte(vtt))); got != want {
		t.Fatalf("got %q", got)
	}
	if again := string(ToSRT([]byte(want))); again != want {
		t.Fatalf("SRT changes: %q", again)
	}
	if got := string(ToSRT([]byte("1\n00:00:01,000 --> 00:00:02,000\nvoc\xea\n"))); !strings.Contains(got, "você") {
		t.Fatalf("latin-1: %q", got)
	}
	for _, none := range []string{"", "WEBVTT\n\n", "texto\n\nqualquer", "00:01.000 --> 00:02.000"} {
		if got := ToSRT([]byte(none)); got != nil {
			t.Errorf("%q gave %q", none, got)
		}
	}
}

func TestTimingDefaults(t *testing.T) {
	d := Timing{Poll: 1}.withDefaults()
	if d.Poll != 1 || d.Start == 0 || d.Keep == 0 || d.Free <= d.Quarantine {
		t.Fatalf("%+v", d)
	}
}

func TestToSRTOffset(t *testing.T) {
	srt := "1\n00:00:00,200 --> 00:00:00,800\nantes\n\n2\n00:00:01,000 --> 00:00:02,000\nolá\n\n3\n00:59:59,800 --> 01:00:00,500\nhora\n\n"
	if got := string(ToSRT([]byte(srt), 0)); got != srt {
		t.Fatalf("zero changed the subtitle: %q", got)
	}
	for _, tc := range []struct {
		name   string
		offset int
		want   string
	}{
		{
			name:   "delay",
			offset: 1500,
			want:   "1\n00:00:01,700 --> 00:00:02,300\nantes\n\n2\n00:00:02,500 --> 00:00:03,500\nolá\n\n3\n01:00:01,300 --> 01:00:02,000\nhora\n\n",
		},
		{
			name:   "advance",
			offset: -1500,
			want:   "1\n00:00:00,000 --> 00:00:00,500\nolá\n\n2\n00:59:58,300 --> 00:59:59,000\nhora\n\n",
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got := string(ToSRT([]byte(srt), tc.offset)); got != tc.want {
				t.Fatalf("got %q, want %q", got, tc.want)
			}
		})
	}
	if got := ToSRT([]byte("1\n00:00:00,200 --> 00:00:00,800\nantes\n"), -1500); got != nil {
		t.Fatalf("a cue before the start survived: %q", got)
	}
}

func TestToSRTResult(t *testing.T) {
	short := "1\n00:00:00,200 --> 00:00:00,800\nantes\n"
	if srt, cleared := ToSRTResult([]byte(short), 0); srt == nil || cleared {
		t.Fatalf("valid subtitle: %q cleared=%v", srt, cleared)
	}
	if srt, cleared := ToSRTResult([]byte(short), -1500); srt != nil || !cleared {
		t.Fatalf("cleared by offset: %q cleared=%v", srt, cleared)
	}
	for _, unreadable := range []string{"", "WEBVTT\n\n", "texto\n\nqualquer", "00:01.000 --> 00:02.000"} {
		if srt, cleared := ToSRTResult([]byte(unreadable), -1500); srt != nil || cleared {
			t.Errorf("unreadable %q: %q cleared=%v", unreadable, srt, cleared)
		}
	}
}

func TestToSRTRejectsNonPositiveIntervals(t *testing.T) {
	for _, end := range []string{"00:09.000", "00:10.000"} {
		for _, offset := range []int{-1500, 0} {
			srt, cleared := ToSRTResult([]byte("00:10.000 --> "+end+"\ninvalid\n"), offset)
			if srt != nil || cleared {
				t.Errorf("end=%s offset=%d: %q cleared=%v", end, offset, srt, cleared)
			}
		}
	}
}

func TestToSRTRejectsInvalidClocks(t *testing.T) {
	for _, bad := range []string{
		"1\n00:00:65,000 --> 00:01:00,000\nx\n",
		"1\n00:65:00,000 --> 01:00:00,000\nx\n",
		"1\n00:00:01,000 --> 00:00:65,000\nx\n",
		"1\n144115188075855872:00:01,000 --> 144115188075855872:00:02,000\nx\n",
	} {
		if got := ToSRT([]byte(bad), 1000); got != nil {
			t.Errorf("invalid clock %q gave %q", bad, got)
		}
		if got := ToSRT([]byte(bad)); got != nil {
			t.Errorf("invalid clock %q without offset gave %q", bad, got)
		}
	}
	mixed := "1\n00:00:01,000 --> 00:00:02,000\nok\n\n2\n00:00:65,000 --> 00:00:66,000\nruim\n"
	want := "1\n00:00:02,000 --> 00:00:03,000\nok\n\n"
	if got := string(ToSRT([]byte(mixed), 1000)); got != want {
		t.Fatalf("valid cue with an invalid neighbour: %q, want %q", got, want)
	}
	long := "1\n100:00:00,000 --> 100:00:01,000\nlonga\n\n"
	if got := string(ToSRT([]byte(long))); got != long {
		t.Fatalf("hours above 99: %q", got)
	}
	wantLong := "1\n100:00:01,000 --> 100:00:02,000\nlonga\n\n"
	if got := string(ToSRT([]byte(long), 1000)); got != wantLong {
		t.Fatalf("hours above 99 shifted: %q, want %q", got, wantLong)
	}
}
