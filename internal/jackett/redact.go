package jackett

import (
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
