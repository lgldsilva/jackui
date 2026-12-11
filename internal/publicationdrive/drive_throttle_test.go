package publicationdrive

import (
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"
	"testing"
	"time"
)

func driveResponse(status int, body, retry string) *http.Response {
	h := http.Header{}
	if retry != "" {
		h.Set("Retry-After", retry)
	}
	return &http.Response{StatusCode: status, Header: h, Body: io.NopCloser(strings.NewReader(body))}
}

func reasonBody(reason string) string {
	return `{"error":{"code":403,"message":"secret https://x/?token=abc","errors":[{"domain":"usageLimits","reason":"` + reason + `","message":"User rate limit exceeded."}]}}`
}

// Rate limits and quotas are throttles (wait and retry), classified by
// Drive's reason; nothing of the body but the known reason is kept.
func TestThrottleOfClassifiesDriveRefusals(t *testing.T) {
	cases := []struct {
		name       string
		resp       *http.Response
		ok         bool
		kind, why  string
		retryAfter time.Duration
	}{
		{"user rate limit (also the 750 GB/day cap)", driveResponse(403, reasonBody("userRateLimitExceeded"), ""), true, ThrottleRate, "userRateLimitExceeded", 0},
		{"project rate limit", driveResponse(403, reasonBody("rateLimitExceeded"), "7"), true, ThrottleRate, "rateLimitExceeded", 7 * time.Second},
		{"storage full", driveResponse(403, reasonBody("storageQuotaExceeded"), ""), true, ThrottleQuota, "storageQuotaExceeded", 0},
		{"daily limit", driveResponse(403, reasonBody("dailyLimitExceeded"), ""), true, ThrottleQuota, "dailyLimitExceeded", 0},
		{"rpc details", driveResponse(403, `{"error":{"details":[{"reason":"RATE_LIMIT_EXCEEDED"}]}}`, ""), true, ThrottleRate, "RATE_LIMIT_EXCEEDED", 0},
		{"429 without a body", driveResponse(429, "", "120"), true, ThrottleRate, "", 2 * time.Minute},
		{"429 with a quota reason", driveResponse(429, reasonBody("quotaExceeded"), ""), true, ThrottleQuota, "quotaExceeded", 0},
		{"403 not a throttle", driveResponse(403, reasonBody("insufficientFilePermissions"), ""), false, "", "", 0},
		{"403 garbage body", driveResponse(403, "<html>", ""), false, "", "", 0},
		{"500", driveResponse(500, reasonBody("userRateLimitExceeded"), ""), false, "", "", 0},
	}
	for _, c := range cases {
		err := fmt.Errorf("wrapped: %w", httpStatus(c.resp))
		got, ok := ThrottleOf(err)
		if ok != c.ok || got.Kind != c.kind || got.Reason != c.why || got.RetryAfter != c.retryAfter {
			t.Fatalf("%s: %+v %v, want ok=%v kind=%s reason=%s retry=%v", c.name, got, ok, c.ok, c.kind, c.why, c.retryAfter)
		}
		if strings.Contains(err.Error(), "token") || strings.Contains(err.Error(), "User rate") {
			t.Fatalf("%s: error leaks the body: %v", c.name, err)
		}
		if status, ok := HTTPStatus(err); !ok || status != c.resp.StatusCode {
			t.Fatalf("%s: HTTPStatus=%d,%v", c.name, status, ok)
		}
	}
	if _, ok := ThrottleOf(errors.New("Drive API HTTP 403")); ok {
		t.Fatal("a plain error is not a throttle")
	}
	if _, ok := ThrottleOf(nil); ok {
		t.Fatal("nil is not a throttle")
	}
}

func TestRetryAfterParsesAndBounds(t *testing.T) {
	now := time.Date(2026, 12, 11, 12, 0, 0, 0, time.UTC)
	for h, want := range map[string]time.Duration{
		"":                              0,
		"0":                             0,
		"-5":                            0,
		"30":                            30 * time.Second,
		"999999999":                     maxRetryAfter,
		"Fri, 11 Dec 2026 12:10:00 GMT": 10 * time.Minute,
		"Fri, 11 Dec 2026 11:00:00 GMT": 0,
		"soon":                          0,
	} {
		if got := retryAfter(h, now); got != want {
			t.Fatalf("Retry-After %q = %v, want %v", h, got, want)
		}
	}
}
