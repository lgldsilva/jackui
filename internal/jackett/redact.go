package jackett

import (
	"io"
	"net/url"
	"regexp"
)

// maskKey hides apiKey in text Jackett (or a proxy in front of it) sent back:
// an error page may echo the request it refused, with the key raw or
// percent-encoded once or twice, with the escapes in either case.
func maskKey(text, apiKey string) string {
	if apiKey == "" {
		return text
	}
	query, path := url.QueryEscape(apiKey), url.PathEscape(apiKey)
	// Longest first: the raw key may be a prefix of its own encoded form.
	pattern := regexp.QuoteMeta(apiKey)
	for _, f := range []string{path, query, url.QueryEscape(path), url.QueryEscape(query)} {
		if f != apiKey {
			pattern = "(?i:" + regexp.QuoteMeta(f) + ")|" + pattern
		}
	}
	return regexp.MustCompile(pattern).ReplaceAllLiteralString(text, "REDACTED")
}

// errorBody is the start of an error page, without apiKey. The page is cut
// after masking, and with room to spare: a key across the cut would not match.
func errorBody(r io.Reader, apiKey string) string {
	margin := 5 * len(apiKey) // each byte twice percent-encoded: %25XX
	raw, _ := io.ReadAll(io.LimitReader(r, int64(maxErrorBodyBytes+margin)))
	text := maskKey(string(raw), apiKey)
	if len(raw) == maxErrorBodyBytes+margin {
		text = text[:max(0, len(text)-margin)]
	}
	return text[:min(len(text), maxErrorBodyBytes)]
}
