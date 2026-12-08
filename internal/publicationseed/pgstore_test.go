package publicationseed

import (
	"context"
	"database/sql"
	"strings"
	"testing"

	"github.com/lgldsilva/jackui/internal/dbtest"
)

const digest = "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"

// insertIntent writes an intent row directly (manifest evidence, so a
// verified row needs no observed journal).
func insertIntent(t *testing.T, db *sql.DB, id, source, state, logical string, requested bool) {
	t.Helper()
	q := `INSERT INTO publication_intents (id, idempotency_key, owner_id, source_node_id, source_path, asset_id, asset_version,
	 destination_id, target_account_id, content_size, content_digest_algorithm, content_digest, state, revision, display_name, seed_requested,
	 remote_account_id, remote_object_id, remote_version, verification_method, verification_algorithm, verification_digest, verified_at, failure)
	 VALUES ($1, 'key-'||$1, 5, 'node-a', $2, 'asset-'||$1, 'v1', $4, 'acct', 5, 'sha256', $6, $3, 1, 'movie.mkv', $5,
	 CASE WHEN $3='remote_verified' THEN 'acct' END, CASE WHEN $3='remote_verified' THEN 'obj-'||$1 END,
	 CASE WHEN $3='remote_verified' THEN 'rev' END, CASE WHEN $3='remote_verified' THEN 'exact_version_full_read' END,
	 CASE WHEN $3='remote_verified' THEN 'sha256' END, CASE WHEN $3='remote_verified' THEN $6 END,
	 CASE WHEN $3='remote_verified' THEN now() END, CASE WHEN $3='failed' THEN 'boom' END)`
	if _, err := db.Exec(q, id, source, state, logical, requested, digest); err != nil {
		t.Fatalf("insert %s: %v", id, err)
	}
}

func insertDestination(t *testing.T, db *sql.DB, logical, seedPath string, enabled bool) {
	t.Helper()
	if _, err := db.Exec(`INSERT INTO publication_drive_destinations (account_id, logical_id, folder_id, seed_path, enabled)
	 VALUES ('acct', $1, 'folder', $2, $3)`, logical, seedPath, enabled); err != nil {
		t.Fatal(err)
	}
}

func TestPGIntentsLifecycle(t *testing.T) {
	db := dbtest.NewIsolatedDB(t)
	s, err := NewPGIntents(db)
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	insertDestination(t, db, "lib", "/mnt/gdrive/jackui", true)
	insertDestination(t, db, "plain", "", true)
	insertDestination(t, db, "off", "/mnt/off", false)
	src := "swarm/" + testHash + "/2"
	insertIntent(t, db, "ok", src, "remote_verified", "lib", true)
	insertIntent(t, db, "not-requested", src+"0", "remote_verified", "lib", false)
	insertIntent(t, db, "publishing", src+"1", "publishing", "lib", true)
	insertIntent(t, db, "local", "torrent/"+testHash+"/2", "remote_verified", "lib", true)
	insertIntent(t, db, "plain-dest", src+"3", "remote_verified", "plain", true)
	insertIntent(t, db, "disabled-dest", src+"4", "remote_verified", "off", true)

	pending, err := s.Pending(ctx)
	if err != nil || len(pending) != 1 {
		t.Fatalf("pending = %+v, %v", pending, err)
	}
	c := pending[0]
	if c.IntentID != "ok" || c.OwnerID != 5 || c.SourcePath != src || c.DisplayName != "movie.mkv" || c.ContentSize != 5 || c.SeedPath != "/mnt/gdrive/jackui" {
		t.Fatalf("candidate = %+v", c)
	}
	if err := s.SetError(ctx, "ok", strings.Repeat("x", 2000)); err != nil {
		t.Fatal(err)
	}
	if pending, _ = s.Pending(ctx); len(pending[0].SeedError) != maxErrorLen {
		t.Fatalf("seed error len = %d", len(pending[0].SeedError))
	}
	if ok, err := s.Link(ctx, "ok", 77); err != nil || !ok {
		t.Fatalf("link = %t, %v", ok, err)
	}
	if ok, err := s.Link(ctx, "ok", 78); err != nil || ok {
		t.Fatalf("second link = %t, %v, want refused", ok, err)
	}
	if ok, _ := s.Link(ctx, "not-requested", 79); ok {
		t.Fatal("linked an intent that does not ask to seed")
	}
	if pending, _ = s.Pending(ctx); len(pending) != 0 {
		t.Fatalf("linked intent still pending: %+v", pending)
	}
	links, err := s.Linked(ctx)
	if err != nil || len(links) != 1 || links[0] != (Link{IntentID: "ok", OwnerID: 5, SourcePath: src, Requested: true, DownloadID: 77}) {
		t.Fatalf("links = %+v, %v", links, err)
	}
	var seedErr string
	if err := db.QueryRow(`SELECT seed_error FROM publication_intents WHERE id='ok'`).Scan(&seedErr); err != nil || seedErr != "" {
		t.Fatalf("link must clear the error: %q %v", seedErr, err)
	}
	if err := s.Unlink(ctx, "ok", 99, true); err != nil {
		t.Fatal(err)
	}
	if links, _ = s.Linked(ctx); len(links) != 1 {
		t.Fatal("unlink of another download id must not apply")
	}
	if err := s.Unlink(ctx, "ok", 77, true); err != nil {
		t.Fatal(err)
	}
	var requested bool
	var dl sql.NullInt64
	if err := db.QueryRow(`SELECT seed_requested, seed_download_id FROM publication_intents WHERE id='ok'`).Scan(&requested, &dl); err != nil || requested || dl.Valid {
		t.Fatalf("after unlink+clear: requested=%t dl=%v err=%v", requested, dl, err)
	}
	if _, err := NewPGIntents(nil); err == nil {
		t.Fatal("nil db accepted")
	}
}

// Requests whose destination is disabled or lost its seed_path get a reason;
// pending rows with an error sort last so failures don't starve new ones.
func TestPGIntentsUnseedableAndOrdering(t *testing.T) {
	db := dbtest.NewIsolatedDB(t)
	s, err := NewPGIntents(db)
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	insertDestination(t, db, "lib", "/mnt/gdrive/jackui", true)
	insertDestination(t, db, "plain", "", true)
	insertDestination(t, db, "off", "/mnt/off", false)
	src := "swarm/" + testHash + "/"
	insertIntent(t, db, "a-failing", src+"1", "remote_verified", "lib", true)
	insertIntent(t, db, "b-fresh", src+"2", "remote_verified", "lib", true)
	insertIntent(t, db, "plain", src+"3", "remote_verified", "plain", true)
	insertIntent(t, db, "off", src+"4", "remote_verified", "off", true)
	insertIntent(t, db, "off-not-requested", src+"5", "remote_verified", "off", false)
	if err := s.SetError(ctx, "a-failing", "file not found on the Drive mount"); err != nil {
		t.Fatal(err)
	}
	pending, err := s.Pending(ctx)
	if err != nil || len(pending) != 2 || pending[0].IntentID != "b-fresh" || pending[1].IntentID != "a-failing" {
		t.Fatalf("pending = %+v, %v", pending, err)
	}
	if err := s.MarkUnseedable(ctx, errNotSeedable.Error()); err != nil {
		t.Fatal(err)
	}
	rows, err := db.Query(`SELECT id FROM publication_intents WHERE seed_error = $1 ORDER BY id`, errNotSeedable.Error())
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	var got []string
	for rows.Next() {
		var id string
		_ = rows.Scan(&id)
		got = append(got, id)
	}
	if strings.Join(got, ",") != "off,plain" {
		t.Fatalf("unseedable = %v", got)
	}
}
