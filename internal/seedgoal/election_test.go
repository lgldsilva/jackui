package seedgoal

import (
	"context"
	"database/sql"
	"database/sql/driver"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/lgldsilva/jackui/internal/dbutil"
)

type electionConnector struct{ driver.Connector }
type electionConn struct{ driver.Conn }
type electionTx struct{ driver.Tx }
type electionRows struct{ driver.Rows }

func (electionConnector) Connect(context.Context) (driver.Conn, error) { return electionConn{}, nil }
func (electionConn) CheckNamedValue(*driver.NamedValue) error          { return nil }
func (electionConn) Close() error                                      { return nil }
func (electionConn) BeginTx(context.Context, driver.TxOptions) (driver.Tx, error) {
	return electionTx{}, nil
}
func (electionTx) Rollback() error     { return nil }
func (electionRows) Columns() []string { return []string{"elected"} }
func (electionRows) Close() error      { return nil }
func (electionRows) Next(dest []driver.Value) error {
	dest[0] = false
	return nil
}

func (electionConn) QueryContext(ctx context.Context, q string, args []driver.NamedValue) (driver.Rows, error) {
	if !strings.Contains(q, "pg_try_advisory_xact_lock(hashtext($1))") || len(args) != 1 || args[0].Value != "jackui.seedgoal" {
		return nil, errors.New("read before election or after losing it")
	}
	if _, ok := ctx.Deadline(); !ok {
		return nil, errors.New("unbounded election")
	}
	return electionRows{}, nil
}

func TestGoalElectionInTick(t *testing.T) {
	db := sql.OpenDB(electionConnector{})
	defer db.Close()
	db.SetMaxOpenConns(1)
	w := Watch{DB: db}
	if notices, err := w.Tick(t.Context(), time.Now()); err != nil || len(notices) > 0 {
		t.Fatalf("losing the election should skip measurement: %v", err)
	}
}

func TestGoalFilterSharesConnection(t *testing.T) {
	db := goalDB(t, 1)
	for _, size := range []int{1, 2} {
		db.SetMaxOpenConns(size)
		ctx, cancel := context.WithTimeout(t.Context(), 3*time.Second)
		called := false
		w := Watch{DB: db, Observe: func(map[string]bool) map[string]Proof { return nil }}
		w.HiddenActive = func(ctx context.Context, _ int, _ []string) (map[string]bool, error) {
			called = true
			var elected bool
			err := dbutil.ReaderFrom(ctx, db).QueryRowContext(ctx, "SELECT EXISTS (SELECT 1 FROM pg_locks WHERE pid=pg_backend_pid() AND locktype='advisory' AND objid=hashtext('jackui.seedgoal')::oid)").Scan(&elected)
			if err != nil || !elected {
				t.Errorf("pool %d: filter outside election transaction: %v", size, err)
			}
			return nil, nil
		}
		_, err := w.Tick(ctx, time.Now())
		cancel()
		if err != nil || !called || db.Stats().InUse != 0 {
			t.Fatalf("pool %d: called=%v, %v", size, called, err)
		}
	}
}
