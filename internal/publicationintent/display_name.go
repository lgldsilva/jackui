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
