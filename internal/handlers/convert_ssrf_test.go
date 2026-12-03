package handlers

import (
	"bytes"
	"context"
	"log"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/gin-gonic/gin"
)

// SEC-2: /api/convert/torrent-to-magnet is a GET any account (guest included)
// can call with an arbitrary URL. It must not let the caller map the private
// network: non-public targets are refused at dial time, and neither the dial
// error nor the upstream HTTP status is echoed back — only a generic message.
// The operator still gets the refused host:port in the server log, with the
// knob to trust it, because a legitimate internal .torrent source would
// otherwise break silently.

const genericConvertFailure = `{"code":"bad_gateway","error":"failed to download .torrent"}`

// captureLog redirects the stdlib logger for the duration of the test.
func captureLog(t *testing.T) *bytes.Buffer {
	t.Helper()
	var buf bytes.Buffer
	prevOut, prevFlags := log.Writer(), log.Flags()
	log.SetOutput(&buf)
	t.Cleanup(func() {
		log.SetOutput(prevOut)
		log.SetFlags(prevFlags)
	})
	return &buf
}

func serveConvert(target string) *httptest.ResponseRecorder {
	gin.SetMode(gin.TestMode)
	w := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(w)
	c.Request = httptest.NewRequest(http.MethodGet,
		"/api/convert/torrent-to-magnet?url="+url.QueryEscape(target), nil)
	convertHandlerForTest()(c)
	return w
}

func TestConvertSSRF_PrivateTargetRefusedAndLoggedForOperator(t *testing.T) {
	logs := captureLog(t)

	w := serveConvert("http://10.0.0.1:9/x.torrent?apikey=SECRET")

	if w.Code != http.StatusBadGateway {
		t.Fatalf("status = %d, want 502; body: %s", w.Code, w.Body.String())
	}
	if got := w.Body.String(); got != genericConvertFailure {
		t.Errorf("body = %s, want only the generic message %s", got, genericConvertFailure)
	}
	out := logs.String()
	if !strings.Contains(out, "10.0.0.1:9") || !strings.Contains(out, "JACKUI_TRUSTED_FETCH_ADDRS") {
		t.Errorf("server log must name the refused host:port and the trust knob, got: %q", out)
	}
	if strings.Contains(out, "SECRET") {
		t.Errorf("server log must not carry the fetched URL (indexer links hold the apikey): %q", out)
	}
}

func TestConvertSSRF_UpstreamStatusNotEchoed(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusTeapot)
	}))
	defer srv.Close()
	trustServer(t, srv)

	w := serveConvert(srv.URL + "/x.torrent")

	if w.Code != http.StatusBadGateway {
		t.Fatalf("status = %d, want 502; body: %s", w.Code, w.Body.String())
	}
	if got := w.Body.String(); got != genericConvertFailure {
		t.Errorf("body = %s, want only the generic message (no upstream status)", got)
	}
}

func TestConvertSSRF_DialErrorNotEchoed(t *testing.T) {
	captureLog(t)

	w := serveConvert("http://127.0.0.1:9/x.torrent")

	if got := w.Body.String(); got != genericConvertFailure {
		t.Errorf("body = %s, want only the generic message (no dial detail)", got)
	}
}

// Owner decision 2026-12-01: more than one internal .torrent source may exist,
// so the handler honours every trusted entry — and still refuses the rest.
func TestConvertSSRF_EveryTrustedSourceConverts(t *testing.T) {
	const hash = "c9a513e47317cd4a8ce2e2f2a2974acbd734ebb3"
	magnetSrv := func() *httptest.Server {
		return httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			w.Header().Set("Location", "magnet:?xt=urn:btih:"+hash)
			w.WriteHeader(http.StatusFound)
		}))
	}
	jackett, other, untrusted := magnetSrv(), magnetSrv(), magnetSrv()
	defer jackett.Close()
	defer other.Close()
	defer untrusted.Close()
	convertTrusted = []string{jackett.Listener.Addr().String(), other.Listener.Addr().String()}
	t.Cleanup(func() { convertTrusted = nil })
	logs := captureLog(t)

	for _, srv := range []*httptest.Server{jackett, other} {
		if w := serveConvert(srv.URL + "/dl/magnetdownload"); w.Code != http.StatusOK || !strings.Contains(w.Body.String(), hash) {
			t.Errorf("trusted %s: status %d body %s, want 200 with the magnet", srv.URL, w.Code, w.Body.String())
		}
	}
	if w := serveConvert(untrusted.URL + "/dl/magnetdownload"); w.Code != http.StatusBadGateway {
		t.Errorf("untrusted loopback: status %d, want 502", w.Code)
	}
	if !strings.Contains(logs.String(), untrusted.Listener.Addr().String()) {
		t.Errorf("refusal should name the untrusted host:port in the log: %q", logs.String())
	}
}

// A trusted source can't be used as a hop to an untrusted one: every redirect
// hop is dialled through the guard again.
func TestConvertSSRF_RedirectToUntrustedIsRefused(t *testing.T) {
	untrusted := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusOK)
	}))
	defer untrusted.Close()
	trusted := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Location", untrusted.URL+"/x.torrent")
		w.WriteHeader(http.StatusFound)
	}))
	defer trusted.Close()
	trustServer(t, trusted)
	logs := captureLog(t)

	w := serveConvert(trusted.URL + "/dl")

	if w.Code != http.StatusBadGateway || w.Body.String() != genericConvertFailure {
		t.Fatalf("status %d body %s, want 502 generic", w.Code, w.Body.String())
	}
	if !strings.Contains(logs.String(), untrusted.Listener.Addr().String()) {
		t.Errorf("log should name the refused hop: %q", logs.String())
	}
}

// Non-refusal failures are still logged for the operator — host only, no
// path/query — so a broken source isn't invisible behind the generic message.
func TestConvertSSRF_OtherFailuresLogHostOnly(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusTeapot)
	}))
	defer srv.Close()
	trustServer(t, srv)
	logs := captureLog(t)

	serveConvert(srv.URL + "/x.torrent?apikey=SECRET")

	out := logs.String()
	if !strings.Contains(out, srv.Listener.Addr().String()) || !strings.Contains(out, "418") {
		t.Errorf("log should carry host:port and status, got %q", out)
	}
	if strings.Contains(out, "SECRET") || strings.Contains(out, "/x.torrent") {
		t.Errorf("log must not carry path or query: %q", out)
	}
}

// A trusted target that fails to connect (Jackett down) takes the generic
// dial-error branch: the log names host:port and the cause, never the URL —
// net/http's *url.Error would otherwise carry the full link with the apikey.
func TestConvertSSRF_TrustedDialFailureLogsHostOnly(t *testing.T) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen: %v", err)
	}
	closedAddr := ln.Addr().String()
	_ = ln.Close()
	convertTrusted = []string{closedAddr}
	t.Cleanup(func() { convertTrusted = nil })
	logs := captureLog(t)

	w := serveConvert("http://" + closedAddr + "/x.torrent?apikey=SECRET")

	if w.Code != http.StatusBadGateway || w.Body.String() != genericConvertFailure {
		t.Fatalf("status %d body %s, want 502 generic", w.Code, w.Body.String())
	}
	out := logs.String()
	if !strings.Contains(out, closedAddr) || !strings.Contains(out, "refused") {
		t.Errorf("log should name host:port and the cause, got %q", out)
	}
	if strings.Contains(out, "SECRET") || strings.Contains(out, "/x.torrent") {
		t.Errorf("log must not carry path or query: %q", out)
	}
}

// The fetch is bound to the caller's request: a client that disconnects must
// not keep a slow upstream fetch running for the full client timeout.
func TestConvertSSRF_FetchFollowsRequestContext(t *testing.T) {
	release := make(chan struct{})
	srv := httptest.NewServer(http.HandlerFunc(func(_ http.ResponseWriter, r *http.Request) {
		select {
		case <-release:
		case <-r.Context().Done():
		}
	}))
	defer srv.Close()
	defer close(release)
	trustServer(t, srv)
	captureLog(t)

	gin.SetMode(gin.TestMode)
	w := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(w)
	ctx, cancel := context.WithTimeout(context.Background(), 200*time.Millisecond)
	defer cancel()
	c.Request = httptest.NewRequest(http.MethodGet,
		"/api/convert/torrent-to-magnet?url="+url.QueryEscape(srv.URL+"/slow.torrent"), nil).WithContext(ctx)

	start := time.Now()
	convertHandlerForTest()(c)

	if elapsed := time.Since(start); elapsed > 5*time.Second {
		t.Fatalf("fetch outlived the request context: %v", elapsed)
	}
	if w.Code != http.StatusBadGateway {
		t.Fatalf("status = %d, want 502", w.Code)
	}
}
