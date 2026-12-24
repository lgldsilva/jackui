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
func RedactURL(err error) error {
	var uerr *url.Error
	if !errors.As(err, &uerr) {
		return err
	}
	return &url.Error{Op: uerr.Op, URL: hostOnly(uerr.URL), Err: redactCause(uerr)}
}

func hostOnly(raw string) string {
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
	return withheldCause{uerr.Err}
}

// withheldCause still answers errors.Is, but has no Unwrap: walking the chain
// must not reach the text it hides.
type withheldCause struct{ cause error }

func (withheldCause) Error() string          { return "detail withheld (it quotes a URL)" }
func (w withheldCause) Is(target error) bool { return errors.Is(w.cause, target) }
