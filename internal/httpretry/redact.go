package httpretry

import (
	"errors"
	"net/url"
	"strings"
)

const urlWithheld = "(URL withheld)"

// RedactURL reduces the URL net/http puts in its errors to scheme and host.
// *url.Error quotes the whole request URL, and the services called here take
// their key in the query (Jackett, TMDB, OMDb) or in the path (trackers), so
// the key would follow the error into logs and API answers. The cause stays in
// the chain. Errors without a URL are returned untouched.
//
// DoFunc applies it already; a caller of http.Client.Do needs it explicitly.
// Text wrapped around the *url.Error is dropped: redact first, then wrap.
func RedactURL(err error) error {
	var uerr *url.Error
	if !errors.As(err, &uerr) {
		return err
	}
	return &url.Error{Op: uerr.Op, URL: HostOnly(uerr.URL), Err: redactCause(uerr)}
}

// HostOnly is what a log line may say about an address that can carry a
// credential in its userinfo, path or query.
func HostOnly(raw string) string {
	u, err := url.Parse(raw)
	if err != nil || u.Host == "" {
		return urlWithheld
	}
	return u.Scheme + "://" + u.Host
}

// redactCause withholds the text of a cause that quotes a URL of its own: the
// target of a redirect net/http could not parse, or the piece of a bad URL
// (a password read as a port) in a parse error.
func redactCause(uerr *url.Error) error {
	msg := uerr.Err.Error()
	if uerr.Op != "parse" && !strings.Contains(msg, "://") && !strings.Contains(msg, "Location header") {
		return uerr.Err
	}
	return withheldCause{cause: uerr.Err, reason: addressFault(msg)}
}

// addressFaults are the reasons net/url gives for refusing an address, without
// the piece of it some of them quote.
var addressFaults = []string{
	"first path segment in URL cannot contain colon",
	"missing protocol scheme",
	"missing ']' in host",
	"invalid port",
	"invalid userinfo",
	"invalid URL escape",
	"invalid control character in URL",
	"invalid character",
}

func addressFault(msg string) string {
	for _, f := range addressFaults {
		if strings.Contains(msg, f) {
			return f
		}
	}
	return "detail withheld (it quotes a URL)"
}

// withheldCause still answers errors.Is, but has no Unwrap: walking the chain
// must not reach the text it hides.
type withheldCause struct {
	cause  error
	reason string
}

func (w withheldCause) Error() string        { return w.reason }
func (w withheldCause) Is(target error) bool { return errors.Is(w.cause, target) }
