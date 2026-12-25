package db_test

import (
	"database/sql"
	"errors"
	"fmt"
	"os"
	"sync"
	"testing"
	"time"

	"github.com/lgldsilva/jackui/internal/dbtest"
)

type privateDB struct {
	t    *testing.T
	pool *sql.DB
	next int
}

func newPrivateDB(t *testing.T) *privateDB {
	d := &privateDB{t: t, pool: dbtest.NewIsolatedDB(t)}
	d.ok(`INSERT INTO users (id, username, password_hash) VALUES (1, 'Rafaella', 'x'), (2, 'ana', 'x')`)
	return d
}

func (d *privateDB) ok(query string, args ...any) {
	d.t.Helper()
	if _, err := d.pool.ExecContext(d.t.Context(), query, args...); err != nil {
		d.t.Fatalf("%s %v: %v", query, args, err)
	}
}

func sqlState(err error) string {
	var coded interface{ SQLState() string }
	if errors.As(err, &coded) {
		return coded.SQLState()
	}
	return ""
}

func (d *privateDB) refused(state, what, query string, args ...any) {
	d.t.Helper()
	if _, err := d.pool.ExecContext(d.t.Context(), query, args...); sqlState(err) != state {
		d.t.Errorf("%s: err = %v, want SQLSTATE %s", what, err, state)
	}
}

const insertDest = `INSERT INTO publication_drive_destinations (account_id, logical_id, folder_id, seed_path, per_user) VALUES ('acct', $1, $2, $3, $4)`

const insertIntent = `INSERT INTO publication_intents (id, idempotency_key, owner_id, source_node_id, source_path, asset_id, asset_version, destination_id,
	target_account_id, content_size, content_digest_algorithm, content_digest, state, revision, display_name, remote_dir)
	VALUES ($1, $1, $2, 'n', 'swarm/x/0', $1, 'v', $3, 'acct', 5, 'sha256', repeat('a', 64), 'staged', 1, 'x', $4)`

func (d *privateDB) intent(owner int, dest, dir string) error {
	d.next++
	_, err := d.pool.ExecContext(d.t.Context(), insertIntent, fmt.Sprintf("i%d", d.next), owner, dest, dir)
	return err
}

func (d *privateDB) holder(folder string) (user int) {
	d.t.Helper()
	err := d.pool.QueryRowContext(d.t.Context(), `SELECT user_id FROM publication_user_folders WHERE folder = $1`, folder).Scan(&user)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		d.t.Fatal(err)
	}
	return user
}

// undo0045 is what a real rollback runs before an older down migration.
func undo0045(t *testing.T, pool *sql.DB) {
	t.Helper()
	raw, err := os.ReadFile("migrations/0045_private_drive_folders.down.sql")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := pool.ExecContext(t.Context(), string(raw)); err != nil {
		t.Fatalf("down 0045: %v", err)
	}
}

func TestMigration0045RoundTrip(t *testing.T) {
	d := newPrivateDB(t)
	d.ok(insertDest, "library", "f1", "/mnt/gdrive", false)
	for _, direction := range []string{"down", "up"} {
		raw, err := os.ReadFile("migrations/0045_private_drive_folders." + direction + ".sql")
		if err != nil {
			t.Fatal(err)
		}
		d.ok(string(raw))
	}
	var perUser bool
	if err := d.pool.QueryRowContext(t.Context(), `SELECT per_user FROM publication_drive_destinations`).Scan(&perUser); err != nil || perUser {
		t.Fatalf("existing destination: per_user = %v (%v), want false", perUser, err)
	}
	if err := d.intent(1, "library", ""); err != nil {
		t.Fatalf("a common destination must keep accepting files at its root: %v", err)
	}
	if d.holder("Rafaella") != 0 {
		t.Error("a common destination must reserve nothing")
	}
}

func TestPrivateDestinationHoldsEachOwnerToTheirFolder(t *testing.T) {
	d := newPrivateDB(t)
	d.ok(insertDest, "library", "f1", "/mnt/gdrive", false)
	d.ok(insertDest, "privado", "f2", "/mnt/gdrive/privado", true)
	for _, dir := range []string{"", "ana", "rafaella", "Rafaella2/x", "Pack [aaaaaaaa]", "ana/Rafaella"} {
		if err := d.intent(1, "privado", dir); sqlState(err) != "JKP01" {
			t.Errorf("remote_dir %q: err = %v, want JKP01", dir, err)
		}
	}
	for _, dir := range []string{"Rafaella", "Rafaella/Pack [aaaaaaaa]/Season 1"} {
		if err := d.intent(1, "privado", dir); err != nil {
			t.Errorf("remote_dir %q: %v", dir, err)
		}
	}
	if err := d.intent(2, "privado", "ana"); err != nil {
		t.Fatal(err)
	}
	if err := d.intent(99, "privado", "ghost"); sqlState(err) != "JKP01" {
		t.Errorf("an unknown owner: err = %v, want JKP01", err)
	}
	if d.holder("Rafaella") != 1 || d.holder("ana") != 2 {
		t.Error("each folder must be reserved to its owner")
	}
	d.refused("JKP01", "moving a publication out", `UPDATE publication_intents SET remote_dir = 'ana' WHERE owner_id = 1`)
	d.refused("JKP01", "sending a common one in", `WITH x AS (SELECT 1) UPDATE publication_intents SET owner_id = 2 WHERE owner_id = 1`)
	d.ok(`UPDATE publication_intents SET seed_requested = true WHERE owner_id = 1`)
}

func TestPrivateFolderNamesAreNotInherited(t *testing.T) {
	d := newPrivateDB(t)
	d.ok(insertDest, "privado", "f2", "/mnt/privado", true)
	if err := d.intent(1, "privado", "Rafaella"); err != nil {
		t.Fatal(err)
	}
	const user = `INSERT INTO users (username, password_hash) VALUES ($1, 'x')`
	const taken = "23505"
	d.refused(taken, "another letter case", user, "rafaella")
	d.refused(taken, "renaming the holder", `UPDATE users SET username = 'Rafa' WHERE id = 1`)
	d.refused(taken, "taking the name", `UPDATE users SET username = 'RAFAELLA' WHERE id = 2`)
	d.ok(`UPDATE users SET username = 'ana2' WHERE id = 2`)
	d.ok(`UPDATE users SET username = username, email = 'r@example.com' WHERE id = 1`)
	d.ok(`DELETE FROM publication_intents`)
	d.ok(`DELETE FROM users WHERE id = 1`)
	d.refused(taken, "the name of a deleted account", user, "Rafaella")
	d.ok(`DELETE FROM publication_user_folders WHERE folder = 'Rafaella'`)
	d.ok(user, "Rafaella")

	// "é" written as one rune and as two is one folder for rclone.
	d.ok(`INSERT INTO users (id, username, password_hash) VALUES (50, U&'Jos\00E9', 'x'), (51, U&'Jose\0301', 'x')`)
	if err := d.intent(50, "privado", "Jos\u00e9"); sqlState(err) != "JKP01" {
		t.Errorf("two accounts share the folder name: err = %v, want JKP01", err)
	}
}

func TestPrivateDestinationChanges(t *testing.T) {
	d := newPrivateDB(t)
	const set = `UPDATE publication_drive_destinations SET per_user = $2 WHERE logical_id = $1`
	d.ok(insertDest, "library", "f1", "/mnt/gdrive", false)
	d.ok(insertDest, "privado", "f2", "/mnt/gdrive/privado", false)
	d.ok(insertDest, "nopath", "f3", "", false)
	d.refused("23514", "no seed_path", set, "nopath", true)
	d.refused("JKP02", "a common destination mounted inside", set, "library", true)
	if err := d.intent(1, "privado", ""); err != nil {
		t.Fatal(err)
	}
	d.refused("JKP02", "turning on with publications", set, "privado", true)
	d.ok(`DELETE FROM publication_intents`)
	d.ok(set, "privado", true)
	d.ok(set, "privado", true)
	d.refused("JKP02", "a common destination below", insertDest, "sub", "f4", "/mnt/gdrive/privado/ana", false)
	d.refused("JKP02", "a common destination on the same Drive folder", insertDest, "alias", "f2", "", false)
	d.refused("JKP02", "moving a common one inside", `UPDATE publication_drive_destinations SET seed_path = '/mnt/gdrive/privado' WHERE logical_id = 'nopath'`)
	d.ok(insertDest, "sibling", "f5", "/mnt/gdrive/privado2", false)
	if err := d.intent(1, "privado", "Rafaella"); err != nil {
		t.Fatal(err)
	}
	d.ok(insertDest, "twin", "f5", "", false)
	d.refused("JKP02", "sharing a Drive folder with a common one", `UPDATE publication_drive_destinations SET per_user = true WHERE logical_id = 'sibling'`)
	d.refused("JKP02", "a private folder inside another", insertDest, "nested", "f6", "/mnt/gdrive/privado/x", true)
	d.refused("JKP02", "turning off with publications", set, "privado", false)
	d.ok(`DELETE FROM publication_intents`)
	d.ok(`DELETE FROM publication_drive_destinations WHERE logical_id = 'privado'`)
	d.refused("JKP02", "reopening a folder that was private", insertDest, "again", "f2", "/mnt/gdrive/privado", false)
}

// Whoever loses the race is refused: a name never ends up with a folder of one
// account and the username of another.
func TestPrivateFolderRaces(t *testing.T) {
	d := newPrivateDB(t)
	d.ok(insertDest, "privado", "f2", "/mnt/privado", true)
	for i := range 25 {
		id, name := 1000+i, fmt.Sprintf("Race%d", i)
		d.ok(`INSERT INTO users (id, username, password_hash) VALUES ($1, $2, 'x')`, id, name)
		var wg sync.WaitGroup
		var published, registered error
		wg.Go(func() {
			_, published = d.pool.ExecContext(t.Context(), insertIntent, name, id, "privado", name)
		})
		wg.Go(func() {
			_, registered = d.pool.ExecContext(t.Context(), `INSERT INTO users (username, password_hash) VALUES (lower($1), 'x')`, name)
		})
		wg.Wait()
		if (published == nil) == (registered == nil) {
			t.Fatalf("round %d: published = %v, registered = %v; exactly one must win", i, published, registered)
		}
	}
}

// A publication and the switch to private never pass each other: whoever comes
// second waits for the first and is refused.
func TestSwitchToPrivateWaitsForPublications(t *testing.T) {
	const enable = `UPDATE publication_drive_destinations SET per_user = true WHERE logical_id = 'privado'`
	for name, x := range map[string]struct{ first, second, state string }{
		"publication first": {"intent", enable, "JKP02"},
		"switch first":      {enable, "intent", "JKP01"},
	} {
		t.Run(name, func(t *testing.T) {
			d := newPrivateDB(t)
			d.ok(insertDest, "privado", "f2", "/mnt/privado", false)
			tx, err := d.pool.BeginTx(t.Context(), nil)
			if err != nil {
				t.Fatal(err)
			}
			defer func() { _ = tx.Rollback() }()
			run := func(exec func(string, ...any) (sql.Result, error), what string) error {
				if what == "intent" {
					_, err := exec(insertIntent, "i", 1, "privado", "")
					return err
				}
				_, err := exec(what)
				return err
			}
			if err := run(tx.Exec, x.first); err != nil {
				t.Fatal(err)
			}
			done := make(chan error, 1)
			go func() { done <- run(d.pool.Exec, x.second) }()
			select {
			case err := <-done:
				t.Fatalf("the second did not wait: %v", err)
			case <-time.After(300 * time.Millisecond):
			}
			if err := tx.Commit(); err != nil {
				t.Fatal(err)
			}
			if err := <-done; sqlState(err) != x.state {
				t.Errorf("err = %v, want SQLSTATE %s", err, x.state)
			}
		})
	}
}
