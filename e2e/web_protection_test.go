//go:build e2e

package e2e

import (
	"net/http"
	"strings"
	"testing"
)

// TestBrowserProtections pins the contract a web page sees: only the app's own
// origin may change state, and only the app may frame itself.
func TestBrowserProtections(t *testing.T) {
	send := func(origin string) *http.Response {
		t.Helper()
		req, err := http.NewRequest(http.MethodPost, env.baseURL+"/api/auth/reset", strings.NewReader(`{}`))
		if err != nil {
			t.Fatal(err)
		}
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("Origin", origin)
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		_ = resp.Body.Close()
		return resp
	}
	if got := send("https://evil.example").StatusCode; got != http.StatusForbidden {
		t.Errorf("foreign origin = %d, want 403", got)
	}
	own := send(env.baseURL)
	if own.StatusCode != http.StatusBadRequest {
		t.Errorf("own origin = %d, want the handler's 400", own.StatusCode)
	}
	if got := own.Header.Get("Content-Security-Policy"); got != "frame-ancestors 'self'" {
		t.Errorf("Content-Security-Policy = %q", got)
	}
}
