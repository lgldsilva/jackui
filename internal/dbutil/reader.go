package dbutil

import (
	"context"
	"database/sql"
)

// Reader is what a read needs of a pool or of a transaction.
type Reader interface {
	QueryContext(ctx context.Context, query string, args ...any) (*sql.Rows, error)
	QueryRowContext(ctx context.Context, query string, args ...any) *sql.Row
}

type readerKey struct{}

// WithReader makes the reads that ask ReaderFrom go through r. For whoever holds
// a transaction others wait for: a read on one more connection could wait for
// them in turn, once they have taken the whole pool.
func WithReader(ctx context.Context, r Reader) context.Context {
	return context.WithValue(ctx, readerKey{}, r)
}

// ReaderFrom returns the reader ctx carries, or pool.
func ReaderFrom(ctx context.Context, pool Reader) Reader {
	if r, ok := ctx.Value(readerKey{}).(Reader); ok {
		return r
	}
	return pool
}
