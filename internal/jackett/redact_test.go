package jackett

import (
	"context"
	"fmt"
	"html"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"
)

const fakeKey = "FAKE/key+with=symbols"

// everyCall runs each request the client makes, by name.
func everyCall(c *Client) map[string]error {
	out := map[string]error{}
	_, out["Search"] = c.Search("q", "", nil)
	_, out["GetIndexers"] = c.GetIndexers()
	_, out["ListIndexers"] = c.ListIndexers()
	_, out["SearchOnIndexer"] = c.SearchOnIndexer(context.Background(), "x", "q", "")
	out["StreamSearch"] = c.StreamSearch(context.Background(), "q", "", nil, time.Second, func(IndexerHit) {})
	out["TestConnection"] = c.TestConnection()
	return out
}

func assertNoKey(t *testing.T, call string, err error) {
	t.Helper()
	low := strings.ToLower(err.Error())
	for _, s := range []string{fakeKey, url.QueryEscape(fakeKey), url.PathEscape(fakeKey), url.QueryEscape(url.QueryEscape(fakeKey))} {
		if strings.Contains(low, strings.ToLower(s)) {
			t.Errorf("%s leaks the key as %q: %v", call, s, err)
		}
	}
}

func TestErrorsNeverCarryTheAPIKey_Unreachable(t *testing.T) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	host := ln.Addr().String()
	_ = ln.Close()
	for call, err := range everyCall(New("http://"+host, fakeKey)) {
		if err == nil {
			t.Fatalf("%s: want an error", call)
		}
		assertNoKey(t, call, err)
		if !strings.Contains(err.Error(), host) || !strings.Contains(err.Error(), "connection refused") {
			t.Errorf("%s: %q lost the host or the cause", call, err)
		}
	}
}

// Jackett (or a proxy in front of it) may echo the request in an error page.
func TestErrorsNeverCarryTheAPIKey_EchoedBody(t *testing.T) {
	for _, status := range []int{http.StatusBadRequest, http.StatusOK} {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.WriteHeader(status)
			key := r.URL.Query().Get("apikey")
			_, _ = fmt.Fprintf(w, `<error code="100" description="bad %s %s %s %s" />`, html.EscapeString(r.URL.RawQuery), key,
				strings.ToLower(url.QueryEscape(key)), url.QueryEscape(url.QueryEscape(key)))
		}))
		for call, err := range everyCall(New(srv.URL, fakeKey)) {
			if err == nil {
				continue // TestConnection only looks at the status
			}
			assertNoKey(t, call, err)
		}
		_, err := New(srv.URL, fakeKey).ListIndexers()
		if err == nil || !strings.Contains(err.Error(), "bad ") || !strings.Contains(err.Error(), "REDACTED") {
			t.Errorf("status %d: %v should keep the rest of the body", status, err)
		}
		srv.Close()
	}
}

func TestMaskKeyLeavesTextWithoutAKeyAlone(t *testing.T) {
	if got := maskKey("invalid API key", ""); got != "invalid API key" {
		t.Errorf("got %q", got)
	}
}

// The address may carry a password (a proxy in front of Jackett).
func TestErrorsNeverCarryTheAddressPassword(t *testing.T) {
	for call, err := range everyCall(New("http://u:s3cr3t@h:bad", fakeKey)) {
		if err == nil || strings.Contains(err.Error(), "s3cr3t") || !strings.Contains(err.Error(), "invalid port") {
			t.Errorf("%s: %v, want the reason without the password", call, err)
		}
	}
}

// The error page is cut: a key across the cut must not leave its first half.
func TestErrorsNeverCarryAKeyCutInHalf(t *testing.T) {
	for _, echo := range []string{fakeKey, url.QueryEscape(url.QueryEscape(fakeKey))} {
		for back := 1; back <= len(echo)+1; back++ {
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
				w.WriteHeader(http.StatusBadRequest) // not retried
				_, _ = fmt.Fprint(w, strings.Repeat("x", maxErrorBodyBytes-back)+echo+strings.Repeat("y", maxErrorBodyBytes))
			}))
			_, err := New(srv.URL, fakeKey).ListIndexers()
			srv.Close()
			if err == nil || strings.Contains(err.Error(), "FAKE") {
				t.Fatalf("cut %d bytes into the key: %.60s…%s", back, err, err.Error()[len(err.Error())-60:])
			}
		}
	}
}
