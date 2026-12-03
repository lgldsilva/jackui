package handlers

import (
	"bytes"
	"log"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"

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
