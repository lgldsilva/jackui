package publicationdrive

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"time"
)

// TokenSource supplies the OAuth access token for every Drive request. A
// Provider with Tokens set ignores Token: each request asks the source, so
// an operation longer than one token's lifetime keeps working.
type TokenSource interface {
	AccessToken(ctx context.Context) (string, error)
}

const (
	defaultTokenEndpoint = "https://oauth2.googleapis.com/token"
	// tokenRefreshMargin refreshes a token this long before it expires.
	tokenRefreshMargin = time.Minute
	tokenTimeout       = 30 * time.Second
)

var errTokenRefresh = errors.New("Drive access token refresh failed")

// RefreshTokenSource trades a long-lived OAuth refresh token (installed-app
// or web client) for short-lived access tokens at Google's token endpoint,
// caching each until shortly before it expires. Errors never carry the
// credentials or the endpoint's answer. Safe for concurrent use.
type RefreshTokenSource struct {
	ClientID, ClientSecret, RefreshToken string
	// Endpoint defaults to Google's; only https://oauth2.googleapis.com is
	// trusted (or loopback http with AllowLoopbackHTTP, tests only).
	Endpoint          string
	Client            *http.Client
	AllowLoopbackHTTP bool

	now func() time.Time // test seam

	mu     sync.Mutex
	token  string
	expiry time.Time
}

func (s *RefreshTokenSource) endpoint() (string, error) {
	e := s.Endpoint
	if e == "" {
		e = defaultTokenEndpoint
	}
	u, err := url.Parse(e)
	if err != nil {
		return "", errTokenRefresh
	}
	if u.Scheme == "https" && strings.EqualFold(u.Hostname(), "oauth2.googleapis.com") {
		return e, nil
	}
	if s.AllowLoopbackHTTP && u.Scheme == "http" && isLoopback(u.Hostname()) {
		return e, nil
	}
	return "", fmt.Errorf("%w: untrusted token endpoint", errTokenRefresh)
}

func (s *RefreshTokenSource) clock() time.Time {
	if s.now != nil {
		return s.now()
	}
	return time.Now()
}

// AccessToken returns a valid access token, refreshing it when needed.
func (s *RefreshTokenSource) AccessToken(ctx context.Context) (string, error) {
	if s == nil || ctx == nil || s.ClientID == "" || s.ClientSecret == "" || s.RefreshToken == "" {
		return "", fmt.Errorf("%w: credentials not configured", errTokenRefresh)
	}
	endpoint, err := s.endpoint()
	if err != nil {
		return "", err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.token != "" && s.clock().Before(s.expiry.Add(-tokenRefreshMargin)) {
		return s.token, nil
	}
	token, lifetime, err := s.refresh(ctx, endpoint)
	if err != nil {
		return "", err
	}
	s.token, s.expiry = token, s.clock().Add(lifetime)
	return token, nil
}

func (s *RefreshTokenSource) refresh(ctx context.Context, endpoint string) (string, time.Duration, error) {
	form := url.Values{"grant_type": {"refresh_token"}, "refresh_token": {s.RefreshToken}, "client_id": {s.ClientID}, "client_secret": {s.ClientSecret}}
	ctx, cancel := context.WithTimeout(ctx, tokenTimeout)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint, strings.NewReader(form.Encode()))
	if err != nil {
		return "", 0, errTokenRefresh
	}
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	client := &http.Client{Transport: boundedTransport, Timeout: tokenTimeout}
	if s.Client != nil {
		copied := *s.Client
		client = &copied
	}
	// Never follow a redirect: it would resend the credentials elsewhere.
	client.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	resp, err := client.Do(req)
	if err != nil {
		if ctx.Err() != nil {
			return "", 0, fmt.Errorf("%w: %w", errTokenRefresh, context.Cause(ctx))
		}
		return "", 0, fmt.Errorf("%w: token endpoint unreachable", errTokenRefresh)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 64<<10))
		return "", 0, fmt.Errorf("%w: HTTP %d", errTokenRefresh, resp.StatusCode)
	}
	var out struct {
		AccessToken string `json:"access_token"`
		ExpiresIn   int64  `json:"expires_in"`
	}
	if err := json.NewDecoder(io.LimitReader(resp.Body, 64<<10)).Decode(&out); err != nil || out.AccessToken == "" || out.ExpiresIn <= 0 {
		return "", 0, fmt.Errorf("%w: malformed answer", errTokenRefresh)
	}
	return out.AccessToken, time.Duration(out.ExpiresIn) * time.Second, nil
}

// bearerTransport sets the Authorization header of every request from a
// TokenSource, on a clone of the request (a RoundTripper must not modify
// its argument).
type bearerTransport struct {
	base http.RoundTripper
	src  TokenSource
}

func (t *bearerTransport) RoundTrip(r *http.Request) (*http.Response, error) {
	token, err := t.src.AccessToken(r.Context())
	if err != nil {
		if r.Body != nil {
			_ = r.Body.Close()
		}
		return nil, err
	}
	clone := r.Clone(r.Context())
	clone.Header.Set("Authorization", "Bearer "+token)
	return t.base.RoundTrip(clone)
}
