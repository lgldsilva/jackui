// Package publicationfence carries a database-issued publication fencing token
// through provider calls so provider-side durable journals can reject stale workers.
// Used only by publicationintent and publicationdrive; nothing in cmd/
// reaches it.
package publicationfence

import "context"

type contextKey struct{}

func WithToken(ctx context.Context, token int64) context.Context {
	return context.WithValue(ctx, contextKey{}, token)
}
func Token(ctx context.Context) int64 {
	if ctx == nil {
		return 0
	}
	token, _ := ctx.Value(contextKey{}).(int64)
	return token
}
