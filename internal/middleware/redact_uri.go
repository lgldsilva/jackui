package middleware

import (
	"net/url"
	"strings"
)

// credentialParams are the query names whose values the access log must never
// carry (see tokenRe for why each credential is sensitive). Free-text search,
// pagination cursors (which encode filenames in Base64URL), and lookup params
// ("q", "search", "cursor", "title", "artist", "album") are masked too so
// query terms and filenames (including incognito chat lookups) do not land in logs.
// Compared after decoding and lower-casing the name.
var credentialParams = map[string]bool{
	"token": true, "apikey": true, "passkey": true, "url": true, "magnet": true,
	"q": true, "search": true, "cursor": true, "title": true, "artist": true, "album": true,
}

// RedactURI masks credential query values in a request URI for the access log.
// Unlike RedactToken, which scans free text and so stops a value at quotes and
// brackets, it splits the query on '&' and replaces the WHOLE value of every
// credential parameter: a request target may carry those characters unescaped
// (`?url=http://h/dl"KEY`), and the handler still reads them as part of the
// value. Names match after percent-decoding, case-insensitively, at every
// occurrence. Everything else still goes through RedactToken, so a credential
// pair nested inside another value is masked as before. The incognito marker is
// dropped, not masked: its presence alone would tell what was played privately.
func RedactURI(uri string) string {
	path, query, ok := strings.Cut(uri, "?")
	if !ok {
		return RedactToken(uri)
	}
	var pairs []string
	for _, p := range strings.Split(query, "&") {
		if name, _, _ := strings.Cut(p, "="); paramName(name) != "incognito" {
			pairs = append(pairs, redactQueryPair(p))
		}
	}
	if len(pairs) == 0 {
		return RedactToken(path)
	}
	return RedactToken(path) + "?" + strings.Join(pairs, "&")
}

func redactQueryPair(pair string) string {
	name, _, hasValue := strings.Cut(pair, "=")
	if hasValue && isCredentialParam(name) {
		return name + "=REDACTED"
	}
	return RedactToken(pair)
}

func isCredentialParam(raw string) bool {
	return credentialParams[paramName(raw)]
}

// paramName decodes a raw query name the way net/url does before a handler sees
// it. An undecodable name is not a parameter net/url would hand to a handler;
// RedactToken still scans it.
func paramName(raw string) string {
	name, err := url.QueryUnescape(raw)
	if err != nil {
		return ""
	}
	return strings.ToLower(name)
}
