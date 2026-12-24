package transmissionrpc

import (
	"strings"
	"testing"
)

// The *arr client hands over the indexer's link; the failure goes back in the
// RPC answer.
func TestFetchTorrentHashErrorHidesTheLink(t *testing.T) {
	_, err := fetchTorrentHash("http://127.0.0.1:1/dl/PASSKEYPATH/x?jackett_apikey=FAKEKEY%2F1")
	if err == nil {
		t.Fatal("want an error")
	}
	for _, s := range []string{"PASSKEYPATH", "FAKEKEY", "apikey"} {
		if strings.Contains(err.Error(), s) {
			t.Errorf("leaks %s: %v", s, err)
		}
	}
	if !strings.Contains(err.Error(), "127.0.0.1:1") {
		t.Errorf("%v should name the host", err)
	}
}
