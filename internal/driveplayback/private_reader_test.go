package driveplayback

import (
	"context"
	"database/sql"
	"database/sql/driver"
	"errors"
	"testing"

	"github.com/lgldsilva/jackui/internal/dbutil"
)

type closedPool struct{ driver.Connector }

type visibilityReader struct{ dbutil.Reader }

var errVisibilityRead = errors.New("read through transaction")

func (visibilityReader) QueryContext(context.Context, string, ...any) (*sql.Rows, error) {
	return nil, errVisibilityRead
}

func TestActiveVisibilityUsesTransactionReader(t *testing.T) {
	db := sql.OpenDB(closedPool{})
	_ = db.Close() // a second connection must never be requested
	g := &Guard{Config: Config{DB: db}}
	ctx := dbutil.WithReader(t.Context(), visibilityReader{})
	if _, err := g.activePrivate(ctx, []string{hashA}); !errors.Is(err, errVisibilityRead) {
		t.Fatalf("visibility tried the pool: %v", err)
	}
}
