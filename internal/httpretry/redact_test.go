package httpretry

import (
	"context"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"
)

const fakeKey = "FAKE/key+123"

func assertNoLeak(t *testing.T, err error) {
	t.Helper()
	for e := err; e != nil; e = errors.Unwrap(e) {
		for _, s := range []string{fakeKey, url.QueryEscape(fakeKey), url.PathEscape(fakeKey), "apikey", "s3cr3t"} {
			if strings.Contains(fmt.Sprintf("%v %+v %q", e, e, e), s) {
				t.Errorf("%T leaks %q: %v", e, s, e)
			}
		}
	}
}

func closedAddr(t *testing.T) string {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	return ln.Addr().String()
}

func TestDoErrorKeepsHostAndCauseWithoutTheKey(t *testing.T) {
	host := closedAddr(t)
	req, _ := http.NewRequest("GET", "http://user:s3cr3t@"+host+"/dl/"+url.PathEscape(fakeKey)+"?apikey="+url.QueryEscape(fakeKey), nil)
	_, err := Do(context.Background(), http.DefaultClient, req, Policy{MaxAttempts: 1})
	assertNoLeak(t, err)
	if !strings.Contains(err.Error(), host) || !strings.Contains(err.Error(), "connection refused") {
		t.Errorf("err = %q, want the host and the cause", err)
	}
	var op *net.OpError
	if !errors.As(err, &op) {
		t.Errorf("the network cause left the chain: %T", err)
	}
}

func TestDoErrorKeepsTimeout(t *testing.T) {
	release := make(chan struct{})
	srv := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) { <-release }))
	defer srv.Close()
	defer close(release)
	req, _ := http.NewRequest("GET", srv.URL+"/?apikey="+url.QueryEscape(fakeKey), nil)
	_, err := Do(context.Background(), &http.Client{Timeout: 20 * time.Millisecond}, req, Policy{MaxAttempts: 1})
	assertNoLeak(t, err)
	var ne net.Error
	if !errors.As(err, &ne) || !ne.Timeout() || !errors.Is(err, context.DeadlineExceeded) {
		t.Errorf("err = %v, want a timeout", err)
	}
}

// net/http quotes the raw target of a redirect it cannot parse.
func TestDoErrorHidesAnUnparsableRedirect(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Location", "http://%zz/?apikey="+url.QueryEscape(fakeKey))
		w.WriteHeader(http.StatusFound)
	}))
	defer srv.Close()
	req, _ := http.NewRequest("GET", srv.URL, nil)
	_, err := Do(context.Background(), http.DefaultClient, req, Policy{MaxAttempts: 1})
	if err == nil {
		t.Fatal("want an error")
	}
	assertNoLeak(t, err)
}

func TestRedactURL(t *testing.T) {
	cause := errors.New("boom")
	quoting := fmt.Errorf("refused http://h/?apikey=%s: %w", fakeKey, cause)
	if got := RedactURL(nil); got != nil {
		t.Errorf("nil became %v", got)
	}
	if got := RedactURL(cause); got != cause {
		t.Errorf("an error without a URL changed: %v", got)
	}
	cases := []struct{ name, raw, want string }{
		{"full", "https://u:s3cr3t@h:1/p/s3cr3t?apikey=K#s3cr3t", `Get "https://h:1": boom`},
		{"opaque", "magnet:?xt=urn:btih:abc&tr=s3cr3t", `Get "(URL withheld)": boom`},
		{"unparseable", "http://%zz/?apikey=K", `Get "(URL withheld)": boom`},
	}
	for _, c := range cases {
		err := RedactURL(fmt.Errorf("outer: %w", &url.Error{Op: "Get", URL: c.raw, Err: cause}))
		if err.Error() != c.want || !errors.Is(err, cause) {
			t.Errorf("%s: %q, want %q with its cause", c.name, err, c.want)
		}
	}
	err := RedactURL(&url.Error{Op: "Get", URL: "http://h", Err: quoting})
	assertNoLeak(t, err)
	if !errors.Is(err, cause) {
		t.Errorf("the identity of a withheld cause was lost: %v", err)
	}
	_, perr := http.NewRequest("GET", "http://u:s3cr3t@h:bad/", nil)
	assertNoLeak(t, RedactURL(perr))
}

// A mistyped address must still say what is wrong with it, without quoting it.
func TestRedactURLKeepsTheReasonOfABadAddress(t *testing.T) {
	for raw, want := range map[string]string{
		"192.168.1.5:9117":        `parse "(URL withheld)": first path segment in URL cannot contain colon`,
		"http://u:s3cr3t@h:9117 ": `parse "(URL withheld)": invalid port`,
		"http://u:s3cr3t":         `parse "(URL withheld)": invalid port`,
		"http://a s3cr3t.h/":      `parse "(URL withheld)": invalid character`,
		"http://[::1:9117":        `parse "(URL withheld)": missing ']' in host`,
		"http://h/%zs3cr3t":       `parse "(URL withheld)": invalid URL escape`,
		"http://h/s3cr3t\n":       `parse "(URL withheld)": invalid control character in URL`,
	} {
		_, err := http.NewRequest("GET", raw, nil)
		got := RedactURL(err)
		assertNoLeak(t, got)
		if got == nil || got.Error() != want {
			t.Errorf("%q: %v, want %s", raw, got, want)
		}
	}
}

func TestDoFuncRedactsABuildError(t *testing.T) {
	_, err := DoFunc(context.Background(), Policy{}, func() (*http.Request, error) {
		return http.NewRequest("GET", "http://u:s3cr3t@h:bad/", nil)
	}, nil)
	if err == nil {
		t.Fatal("want an error")
	}
	assertNoLeak(t, err)
}

func TestDoFuncRedactsAnErrorItDoesNotRetry(t *testing.T) {
	_, err := DoFunc(context.Background(), Policy{RetryOn: func(*http.Response, error) bool { return false }}, func() (*http.Request, error) {
		return http.NewRequest("GET", "http://127.0.0.1:1/?apikey="+url.QueryEscape(fakeKey), nil)
	}, http.DefaultClient.Do)
	if err == nil {
		t.Fatal("want an error")
	}
	assertNoLeak(t, err)
}
