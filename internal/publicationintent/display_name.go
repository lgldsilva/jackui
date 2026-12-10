package publicationintent

import (
	"context"
	"strings"
	"unicode"
	"unicode/utf8"
)

// MaxDisplayName is the schema's bound on a display name (runes).
const MaxDisplayName = 1024

// ValidDisplayName reports whether name can name one remote object: a single
// non-blank path component of valid UTF-8 without control characters (the
// same rule migration 0026 enforces).
func ValidDisplayName(name string) bool {
	if !utf8.ValidString(name) || utf8.RuneCountInString(name) > MaxDisplayName || strings.TrimSpace(name) == "" {
		return false
	}
	if name == "." || name == ".." || strings.ContainsRune(name, '/') {
		return false
	}
	return strings.IndexFunc(name, unicode.IsControl) < 0
}

// MaxRemoteDir is the schema's bound on a remote folder path (characters).
const MaxRemoteDir = 4096

// ValidRemoteDir reports whether dir is a usable folder path under a
// destination: "" (the destination itself) or '/'-joined components that
// each obey ValidDisplayName (the rule migration 0029 enforces).
func ValidRemoteDir(dir string) bool {
	if dir == "" {
		return true
	}
	if utf8.RuneCountInString(dir) > MaxRemoteDir {
		return false
	}
	for _, part := range strings.Split(dir, "/") {
		if !ValidDisplayName(part) || strings.TrimSpace(part) != part {
			return false
		}
	}
	return true
}

type displayNameKey struct{}

// WithDisplayName carries the name the provider should give the object it
// creates for this upload. It names the object only: the operation key stays
// the provider's state and lookup key.
func WithDisplayName(ctx context.Context, name string) context.Context {
	if name == "" {
		return ctx
	}
	return context.WithValue(ctx, displayNameKey{}, name)
}

// DisplayNameFrom returns the name WithDisplayName stored, or "".
func DisplayNameFrom(ctx context.Context) string {
	name, _ := ctx.Value(displayNameKey{}).(string)
	return name
}

type remoteDirKey struct{}

// WithRemoteDir carries the folder path (under the destination) the provider
// should place the object in; "" leaves ctx unchanged (destination root).
func WithRemoteDir(ctx context.Context, dir string) context.Context {
	if dir == "" {
		return ctx
	}
	return context.WithValue(ctx, remoteDirKey{}, dir)
}

// RemoteDirFrom returns the folder path WithRemoteDir stored, or "".
func RemoteDirFrom(ctx context.Context) string {
	dir, _ := ctx.Value(remoteDirKey{}).(string)
	return dir
}

// withPlacement carries an intent's object name and folder to the provider.
func withPlacement(ctx context.Context, in Intent) context.Context {
	return WithRemoteDir(WithDisplayName(ctx, in.DisplayName), in.RemoteDir)
}

type intentIDKey struct{}

// WithIntentID marks the upload context with the intent it runs for, so a
// stager can attribute the body it opens (live progress per intent).
func WithIntentID(ctx context.Context, id string) context.Context {
	if id == "" {
		return ctx
	}
	return context.WithValue(ctx, intentIDKey{}, id)
}

// IntentIDFrom returns the id WithIntentID stored, or "".
func IntentIDFrom(ctx context.Context) string {
	id, _ := ctx.Value(intentIDKey{}).(string)
	return id
}
