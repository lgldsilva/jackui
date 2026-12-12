package db_test

import (
	"context"
	"os"
	"testing"

	"github.com/lgldsilva/jackui/internal/dbtest"
)

// TestMigration0035RoundTrip locks the 0035 down→up round trip: held items
// fall back to failed on down, and the new states/columns are checked.
func TestMigration0035RoundTrip(t *testing.T) {
	pool := dbtest.NewIsolatedDB(t)
	ctx := context.Background()
	const ins = `INSERT INTO watch_folder_items(info_hash, destination, alias, claim_token, processing_path, file_name, state, owner_id, hold, seed)
	 VALUES($1, 'drive:a/l', 'drive', $2, 'p', 'f.torrent', $3, 1, $4, true)`
	h := func(c byte) string {
		b := []byte("0123456789abcdef0123456789abcdef0123456")
		return string(append(b, c))
	}
	if _, err := pool.ExecContext(ctx, ins, h('0'), "00000000000000aa", "held", "review"); err != nil {
		t.Fatal(err)
	}
	for name, args := range map[string][]any{
		"bad state": {h('1'), "00000000000000bb", "weird", ""},
		"bad hold":  {h('2'), "00000000000000cc", "held", "later"},
	} {
		if _, err := pool.ExecContext(ctx, ins, args...); err == nil {
			t.Errorf("%s: insert must be refused", name)
		}
	}
	run := func(f string) {
		sqlText, err := os.ReadFile(f)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := pool.ExecContext(ctx, string(sqlText)); err != nil {
			t.Fatalf("%s: %v", f, err)
		}
	}
	run("migrations/0035_watch_folder_held.down.sql")
	var state string
	if err := pool.QueryRowContext(ctx, `SELECT state FROM watch_folder_items WHERE claim_token='00000000000000aa'`).Scan(&state); err != nil || state != "failed" {
		t.Fatalf("down must fail held items: %q %v", state, err)
	}
	cols := func() int {
		var n int
		if err := pool.QueryRowContext(ctx, `SELECT count(*) FROM information_schema.columns
		 WHERE table_schema = current_schema() AND table_name='downloads' AND column_name='seed_after'`).Scan(&n); err != nil {
			t.Fatal(err)
		}
		return n
	}
	if n := cols(); n != 0 {
		t.Fatalf("down must drop seed_after: %d", n)
	}
	run("migrations/0035_watch_folder_held.up.sql")
	if n := cols(); n != 1 {
		t.Fatalf("up must add seed_after back: %d", n)
	}
	if _, err := pool.ExecContext(ctx, ins, h('3'), "00000000000000dd", "start", "paused"); err != nil {
		t.Fatalf("up again: %v", err)
	}
}
