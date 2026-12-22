package streamer

import (
	"context"
	"errors"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
)

// Every .torrent fetch failure is ErrTorrentFetch, names the host, and never
// carries the URL path or query — Jackett links get the apikey injected
// server-side, and these errors reach logs, the downloads queue and handlers.
func TestAddFromTorrentURL_FetchErrorsNameHostOnly(t *testing.T) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen: %v", err)
	}
	closed := ln.Addr().String()
	_ = ln.Close()

	teapot := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusTeapot)
	}))
	defer teapot.Close()
	garbage := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write([]byte("<html>not a torrent</html>"))
	}))
	defer garbage.Close()

	cases := []struct {
		name, jackett, want string
	}{
		{"dial", "http://" + closed, "connection refused"},
		{"status", teapot.URL, "HTTP 418"},
		{"body", garbage.URL, "parse"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			s := NewForTesting()
			s.UpdateJackett(tc.jackett, "SUPERSECRETKEY")
			u, _ := url.Parse(tc.jackett)

			_, _, err := s.addFromTorrentURL(context.Background(), tc.jackett+"/dl/x?path=PRIVATEPATH", nil)

			if !errors.Is(err, ErrTorrentFetch) {
				t.Fatalf("err = %v, want ErrTorrentFetch", err)
			}
			msg := err.Error()
			if !strings.Contains(msg, u.Host) || !strings.Contains(msg, tc.want) {
				t.Errorf("err %q should name host %s and cause %q", msg, u.Host, tc.want)
			}
			for _, secret := range []string{"SUPERSECRETKEY", "PRIVATEPATH", "/dl/x"} {
				if strings.Contains(msg, secret) {
					t.Errorf("err %q leaks %s", msg, secret)
				}
			}
		})
	}
}

func TestTorrentFetchErrKeepsCauseChain(t *testing.T) {
	cause := errors.New("boom")
	err := torrentFetchErr("h:1", &url.Error{Op: "Get", URL: "http://h:1/p?apikey=K", Err: cause})
	if !errors.Is(err, ErrTorrentFetch) || !errors.Is(err, cause) {
		t.Fatalf("err = %v, want both ErrTorrentFetch and the cause in the chain", err)
	}
	if strings.Contains(err.Error(), "apikey") {
		t.Fatalf("url.Error URL leaked: %q", err.Error())
	}
}

func TestFetchHostHelpers(t *testing.T) {
	if got := urlHost("%zz"); got != "(unparseable URL)" {
		t.Errorf("urlHost(bad) = %q", got)
	}
	if got := responseHost(&http.Response{}); got != "(unknown host)" {
		t.Errorf("responseHost(no request) = %q", got)
	}
}

// A source net/http can't even turn into a request is still a fetch failure,
// without echoing the raw URL back.
func TestAddFromTorrentURL_UnparseableURL(t *testing.T) {
	_, _, err := NewForTesting().addFromTorrentURL(context.Background(), "http://%zz/x?apikey=K", nil)
	if !errors.Is(err, ErrTorrentFetch) || !strings.Contains(err.Error(), "(unparseable URL)") {
		t.Fatalf("err = %v, want ErrTorrentFetch naming an unparseable URL", err)
	}
	if strings.Contains(err.Error(), "apikey") {
		t.Fatalf("raw URL leaked: %q", err.Error())
	}
}
