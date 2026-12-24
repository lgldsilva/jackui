package downloads

import (
	"bytes"
	"log"
	"net"
	"strings"
	"testing"

	"github.com/lgldsilva/jackui/internal/jackett"
)

// The production leak: the failed re-search wrote the request URL, API key
// included, to the log.
func TestDiscoverSourcesDoesNotLogTheJackettKey(t *testing.T) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	host := ln.Addr().String()
	_ = ln.Close()

	var buf bytes.Buffer
	prev := log.Writer()
	log.SetOutput(&buf)
	defer log.SetOutput(prev)
	w := &Worker{jackett: jackett.New("http://"+host, "FAKE/key+1")}
	w.discoverSources(Download{ID: 7, Name: "Some.Show.S01E01.1080p"})

	got := buf.String()
	if !strings.Contains(got, "rotation re-search #7 failed") || !strings.Contains(got, host) || !strings.Contains(got, "connection refused") {
		t.Fatalf("log = %q, want the failure, the host and the cause", got)
	}
	for _, s := range []string{"FAKE", "apikey"} {
		if strings.Contains(got, s) {
			t.Errorf("log leaks %q: %q", s, got)
		}
	}
}
