package publicationdrive

import (
	"encoding/json"
	"net/http"
	"strconv"
	"strings"
	"time"
)

// Drive refuses work it will accept later in two ways, and neither may fail
// a publication for good: a RATE limit (too many requests per user or
// project: seconds to minutes) and a QUOTA (the 750 GB a day an account may
// upload, a full Drive, a download quota: hours). Both arrive as 403 (or
// 429) with a reason in the JSON error body. The daily upload cap is
// reported as "userRateLimitExceeded" too, so a caller cannot tell it from a
// short rate limit by the reason alone: it should back off progressively.
const (
	ThrottleRate  = "rate_limit"
	ThrottleQuota = "quota"
)

// Throttle is a sanitized "come back later" from Drive.
type Throttle struct {
	// Kind is ThrottleRate or ThrottleQuota.
	Kind string
	// Reason is Drive's reason code (from a fixed set), for logs and the UI.
	Reason string
	// RetryAfter is Drive's Retry-After, when it sent one (0 otherwise).
	RetryAfter time.Duration
}

var throttleReasons = map[string]string{
	"userRateLimitExceeded":    ThrottleRate,
	"rateLimitExceeded":        ThrottleRate,
	"sharingRateLimitExceeded": ThrottleRate,
	"RATE_LIMIT_EXCEEDED":      ThrottleRate,
	"dailyLimitExceeded":       ThrottleQuota,
	"quotaExceeded":            ThrottleQuota,
	"storageQuotaExceeded":     ThrottleQuota,
	"uploadLimitExceeded":      ThrottleQuota,
	"downloadQuotaExceeded":    ThrottleQuota,
	"QUOTA_EXCEEDED":           ThrottleQuota,
}

// maxRetryAfter bounds a Retry-After taken from the response.
const maxRetryAfter = 24 * time.Hour

// ThrottleOf reports whether err is Drive asking to retry later: a 429, or a
// 403 whose reason is a rate limit or a quota. Any other error is not.
func ThrottleOf(err error) (Throttle, bool) {
	var h *apiError
	if !asAPIError(err, &h) {
		return Throttle{}, false
	}
	kind, known := throttleReasons[h.reason]
	switch {
	case h.status == http.StatusTooManyRequests:
		if !known {
			kind = ThrottleRate
		}
	case h.status == http.StatusForbidden && known:
	default:
		return Throttle{}, false
	}
	return Throttle{Kind: kind, Reason: h.reason, RetryAfter: h.retryAfter}, true
}

// driveErrorBody is the part of Drive's JSON error read here: the v2/v3
// "errors" list and the newer google.rpc "details" both carry a reason.
type driveErrorBody struct {
	Error struct {
		Errors []struct {
			Reason string `json:"reason"`
		} `json:"errors"`
		Details []struct {
			Reason string `json:"reason"`
		} `json:"details"`
	} `json:"error"`
}

// throttleReason extracts a KNOWN throttle reason from an error body (""
// otherwise): nothing else of the body is kept, so no message, URL or id
// can leak into an error string.
func throttleReason(body []byte) string {
	var b driveErrorBody
	if json.Unmarshal(body, &b) != nil {
		return ""
	}
	for _, e := range b.Error.Errors {
		if _, ok := throttleReasons[e.Reason]; ok {
			return e.Reason
		}
	}
	for _, d := range b.Error.Details {
		if _, ok := throttleReasons[d.Reason]; ok {
			return d.Reason
		}
	}
	return ""
}

// retryAfter parses a Retry-After header (seconds or an HTTP date).
func retryAfter(h string, now time.Time) time.Duration {
	h = strings.TrimSpace(h)
	if h == "" {
		return 0
	}
	var d time.Duration
	if secs, err := strconv.ParseInt(h, 10, 64); err == nil {
		if secs <= 0 {
			return 0
		}
		d = time.Duration(min(secs, int64(maxRetryAfter/time.Second))) * time.Second
	} else if at, err := http.ParseTime(h); err == nil {
		d = at.Sub(now)
	}
	return max(0, min(d, maxRetryAfter))
}
