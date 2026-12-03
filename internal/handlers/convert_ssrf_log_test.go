package handlers

import (
	"context"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

// net/http parses a redirect's Location before CheckRedirect runs and puts the
// raw value in its error, so a malformed Location carrying a key must not reach
// the log through that error text.
func TestConvertSSRF_MalformedRedirectNotLogged(t *testing.T) {
	logs := captureLog(t)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Location", "http://indexer.example/PRIVPATH/%zz?apikey=SECRET")
		w.WriteHeader(http.StatusFound)
	}))
	defer srv.Close()
	trustServer(t, srv)

	w := serveConvert(srv.URL + "/dl/x")

	if got := w.Body.String(); got != genericConvertFailure {
		t.Errorf("body = %s, want %s", got, genericConvertFailure)
	}
	for _, leak := range []string{"SECRET", "PRIVPATH", "apikey"} {
		if strings.Contains(logs.String(), leak) {
			t.Errorf("log leaks %q: %s", leak, logs.String())
		}
	}
	if !strings.Contains(logs.String(), srv.Listener.Addr().String()) {
		t.Errorf("log should still name the host, got %s", logs.String())
	}
}

func TestDescribeFetchErr(t *testing.T) {
	dial := &net.OpError{Op: "dial", Net: "tcp", Err: errors.New("connection refused")}
	cases := []struct {
		err  error
		want string
	}{
		{fmt.Errorf("get: %w", context.DeadlineExceeded), "timeout"},
		{fmt.Errorf("get: %w", context.Canceled), "canceled"},
		{&net.DNSError{Err: "no such host", Name: "nas.lan"}, "lookup nas.lan: no such host"},
		{dial, dial.Error()},
		{errors.New(`failed to parse Location header "http://x/?apikey=K"`), "request failed (detail withheld: may quote upstream data)"},
	}
	for _, c := range cases {
		if got := describeFetchErr(c.err); got != c.want {
			t.Errorf("describeFetchErr(%v) = %q, want %q", c.err, got, c.want)
		}
	}
}
