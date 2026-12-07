package publicationdrive

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"
)

// tokenServer is an OAuth token endpoint that hands out fixture-token.
type tokenServer struct {
	mu       sync.Mutex
	forms    []map[string]string
	status   int
	expires  int
	srv      *httptest.Server
	accessTo string
}

func newTokenServer(t *testing.T) *tokenServer {
	t.Helper()
	ts := &tokenServer{expires: 3600, accessTo: "fixture-token"}
	ts.srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if err := r.ParseForm(); err != nil || r.Method != http.MethodPost {
			http.Error(w, "bad", http.StatusBadRequest)
			return
		}
		ts.mu.Lock()
		defer ts.mu.Unlock()
		form := map[string]string{}
		for k := range r.PostForm {
			form[k] = r.PostForm.Get(k)
		}
		ts.forms = append(ts.forms, form)
		if ts.status != 0 {
			http.Error(w, `{"error":"invalid_grant","error_description":"echo super-secret-refresh"}`, ts.status)
			return
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"access_token": ts.accessTo, "expires_in": ts.expires, "token_type": "Bearer"})
	}))
	t.Cleanup(ts.srv.Close)
	return ts
}

func (ts *tokenServer) refreshes() int { ts.mu.Lock(); defer ts.mu.Unlock(); return len(ts.forms) }

func refreshSource(ts *tokenServer, clock *fakeClock) *RefreshTokenSource {
	return &RefreshTokenSource{ClientID: "client-id", ClientSecret: "client-secret", RefreshToken: "super-secret-refresh",
		Endpoint: ts.srv.URL, Client: ts.srv.Client(), AllowLoopbackHTTP: true, now: clock.Now}
}

// The Provider sends the access token the refresh source holds, refreshing
// it only when it is about to expire.
func TestProviderUsesARefreshedAccessToken(t *testing.T) {
	p, fs := newFolderServer(t)
	fs.folders["folder-1"] = folderMeta("folder-1", "")
	ts := newTokenServer(t)
	clock := &fakeClock{now: time.Unix(1_700_000_000, 0)}
	p.Token = ""
	p.Tokens = refreshSource(ts, clock)
	ctx := context.Background()

	if err := p.CheckFolder(ctx, driveAccount, DriveDestination{FolderID: "folder-1"}); err != nil {
		t.Fatalf("CheckFolder: %v", err)
	}
	if err := p.CheckFolder(ctx, driveAccount, DriveDestination{FolderID: "folder-1"}); err != nil {
		t.Fatal(err)
	}
	if n := ts.refreshes(); n != 1 {
		t.Fatalf("refreshes=%d, want the token reused while valid", n)
	}
	f := ts.forms[0]
	if f["grant_type"] != "refresh_token" || f["refresh_token"] != "super-secret-refresh" || f["client_id"] != "client-id" || f["client_secret"] != "client-secret" {
		t.Fatalf("refresh form=%v", f)
	}
	clock.advance(3600*time.Second - 30*time.Second) // inside the early-refresh margin
	if err := p.CheckFolder(ctx, driveAccount, DriveDestination{FolderID: "folder-1"}); err != nil {
		t.Fatal(err)
	}
	if n := ts.refreshes(); n != 2 {
		t.Fatalf("refreshes=%d, want a refresh before expiry", n)
	}
}

// A failed refresh fails the call without leaking the refresh token or the
// endpoint's answer, and is retried on the next call.
func TestARefreshFailureFailsTheCallWithoutLeakingSecrets(t *testing.T) {
	p, fs := newFolderServer(t)
	fs.folders["folder-1"] = folderMeta("folder-1", "")
	ts := newTokenServer(t)
	ts.status = http.StatusBadRequest
	p.Token = ""
	p.Tokens = refreshSource(ts, &fakeClock{now: time.Unix(1_700_000_000, 0)})
	err := p.CheckFolder(context.Background(), driveAccount, DriveDestination{FolderID: "folder-1"})
	if err == nil {
		t.Fatal("CheckFolder succeeded without a token")
	}
	if strings.Contains(err.Error(), "super-secret") || strings.Contains(err.Error(), "client-secret") {
		t.Fatalf("error leaks a secret: %v", err)
	}
	fs.mu.Lock()
	reached := len(fs.requests)
	fs.mu.Unlock()
	if reached != 0 {
		t.Fatalf("Drive was called %d times without a token", reached)
	}
	ts.mu.Lock()
	ts.status = 0
	ts.mu.Unlock()
	if err := p.CheckFolder(context.Background(), driveAccount, DriveDestination{FolderID: "folder-1"}); err != nil {
		t.Fatalf("after the endpoint recovered: %v", err)
	}
}

func TestRefreshTokenSourceRefusesAnUntrustedEndpointOrMissingCredentials(t *testing.T) {
	ctx := context.Background()
	for name, src := range map[string]*RefreshTokenSource{
		"plain http":     {ClientID: "a", ClientSecret: "b", RefreshToken: "c", Endpoint: "http://oauth2.googleapis.com/token"},
		"other host":     {ClientID: "a", ClientSecret: "b", RefreshToken: "c", Endpoint: "https://evil.example/token"},
		"no refresh":     {ClientID: "a", ClientSecret: "b"},
		"no client":      {ClientSecret: "b", RefreshToken: "c"},
		"loopback, flag": {ClientID: "a", ClientSecret: "b", RefreshToken: "c", Endpoint: "http://127.0.0.1:1/token"},
	} {
		if _, err := src.AccessToken(ctx); err == nil {
			t.Fatalf("%s: accepted", name)
		}
	}
	var nilSrc *RefreshTokenSource
	if _, err := nilSrc.AccessToken(ctx); err == nil {
		t.Fatal("nil source accepted")
	}
}

// Without Token or Tokens the Provider refuses to act.
func TestProviderNeedsATokenOrATokenSource(t *testing.T) {
	p, _ := newFolderServer(t)
	p.Token = ""
	if err := p.CheckFolder(context.Background(), driveAccount, DriveDestination{FolderID: "folder-1"}); err == nil {
		t.Fatal("a provider without credentials acted")
	}
}

// A redirect from the token endpoint is not followed: following a 307 would
// resend the refresh token and client secret to wherever it points.
func TestRefreshTokenSourceDoesNotFollowRedirects(t *testing.T) {
	var leaked sync.Mutex
	hits := 0
	elsewhere := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		leaked.Lock()
		hits++
		leaked.Unlock()
	}))
	t.Cleanup(elsewhere.Close)
	redirect := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, elsewhere.URL, http.StatusTemporaryRedirect)
	}))
	t.Cleanup(redirect.Close)
	src := &RefreshTokenSource{ClientID: "a", ClientSecret: "b", RefreshToken: "c", Endpoint: redirect.URL, AllowLoopbackHTTP: true}
	_, err := src.AccessToken(context.Background())
	if err == nil {
		t.Fatal("a redirected refresh succeeded")
	}
	if strings.Contains(err.Error(), "%!") {
		t.Fatalf("garbled error: %v", err)
	}
	leaked.Lock()
	defer leaked.Unlock()
	if hits != 0 {
		t.Fatalf("the refresh form was resent to the redirect target %d times", hits)
	}
}
