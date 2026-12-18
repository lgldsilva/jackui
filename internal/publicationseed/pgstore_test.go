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
	dbtest.SeedUsers(t, db, 5)
	s, err := NewPGIntents(db)
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	insertDestination(t, db, "lib", "/mnt/gdrive/jackui", true)
	grantLib(t, db)
	insertDestination(t, db, "plain", "", true)
	insertDestination(t, db, "off", "/mnt/off", false)
	src := "swarm/" + testHash + "/2"
	insertIntent(t, db, "ok", src, "remote_verified", "lib", true)
	insertIntent(t, db, "not-requested", src+"0", "remote_verified", "lib", false)
	insertIntent(t, db, "publishing", src+"1", "publishing", "lib", true)
	insertIntent(t, db, "local", "torrent/"+testHash+"/2", "remote_verified", "lib", true)
	insertIntent(t, db, "plain-dest", src+"3", "remote_verified", "plain", true)
	insertIntent(t, db, "disabled-dest", src+"4", "remote_verified", "off", true)

	pending, err := s.Pending(ctx, "")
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
	if pending, _ = s.Pending(ctx, ""); len(pending[0].SeedError) != maxErrorLen {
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
	if pending, _ = s.Pending(ctx, ""); len(pending) != 0 {
		t.Fatalf("linked intent still pending: %+v", pending)
	}
	links, err := s.Linked(ctx)
	if err != nil || len(links) != 1 || links[0] != (Link{IntentID: "ok", OwnerID: 5, SourcePath: src, Requested: true, DownloadID: 77, Destination: "acct/lib"}) {
		t.Fatalf("links = %+v, %v", links, err)
	}
	var seedErr string
	if err := db.QueryRow(`SELECT seed_error FROM publication_intents WHERE id='ok'`).Scan(&seedErr); err != nil || seedErr != "" {
		t.Fatalf("link must clear the error: %q %v", seedErr, err)
	}
	if err := s.Unlink(ctx, "ok", 99); err != nil {
		t.Fatal(err)
	}
	if links, _ = s.Linked(ctx); len(links) != 1 {
		t.Fatal("unlink of another download id must not apply")
	}
	if err := s.Forget(ctx, "ok", 77, errSeedRemoved.Error()); err != nil {
		t.Fatal(err)
	}
	var requested bool
	var dl sql.NullInt64
	if err := db.QueryRow(`SELECT seed_requested, seed_download_id, seed_error FROM publication_intents WHERE id='ok'`).Scan(&requested, &dl, &seedErr); err != nil ||
		requested || dl.Valid || seedErr != errSeedRemoved.Error() {
		t.Fatalf("after forget: requested=%t dl=%v err=%q %v", requested, dl, seedErr, err)
	}
	if ok, _ := s.Link(ctx, "ok", 80); ok {
		t.Fatal("a forgotten request must not be linked again")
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
	pending, err := s.Pending(ctx, "")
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

// Refused candidates rotate after the cursor (wrapping), healthy ones always
// come first.
func TestPGIntentsPendingRotatesRefusedCandidates(t *testing.T) {
	db := dbtest.NewIsolatedDB(t)
	s, err := NewPGIntents(db)
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	insertDestination(t, db, "lib", "/mnt/gdrive/jackui", true)
	src := "swarm/" + testHash + "/"
	for i, id := range []string{"r-a", "r-b", "r-c", "z-fresh"} {
		insertIntent(t, db, id, src+string(rune('0'+i)), "remote_verified", "lib", true)
		if id != "z-fresh" {
			if err := s.SetError(ctx, id, "waiting"); err != nil {
				t.Fatal(err)
			}
		}
	}
	order := func(after string) string {
		pending, err := s.Pending(ctx, after)
		if err != nil {
			t.Fatal(err)
		}
		var ids []string
		for _, c := range pending {
			ids = append(ids, c.IntentID)
		}
		return strings.Join(ids, ",")
	}
	if got := order(""); got != "z-fresh,r-a,r-b,r-c" {
		t.Fatalf("no cursor = %s", got)
	}
	if got := order("r-b"); got != "z-fresh,r-c,r-a,r-b" {
		t.Fatalf("after r-b = %s", got)
	}
}

// Orphans: kept rows no intent links, older than the grace period (a row
// being created and linked right now is not one).
func TestPGIntentsOrphanSeeds(t *testing.T) {
	db := dbtest.NewIsolatedDB(t)
	s, err := NewPGIntents(db)
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	insertDestination(t, db, "lib", "/mnt/gdrive/jackui", true)
	if _, err := db.Exec(`INSERT INTO users(id, username, password_hash) VALUES (5, 'seed-owner', '')`); err != nil {
		t.Fatal(err)
	}
	add := func(idx int, keep bool, age string) int64 {
		var id int64
		if err := db.QueryRow(`INSERT INTO downloads (user_id, info_hash, file_index, file_path, file_size, name, magnet, status, keep_seeding, created_at)
		 VALUES (5, $1, $2, '/x', 5, 'movie.mkv', 'magnet:?xt=urn:btih:'||$1, 'completed', $3, now() - $4::interval) RETURNING id`,
			testHash, idx, keep, age).Scan(&id); err != nil {
			t.Fatal(err)
		}
		return id
	}
	orphan := add(0, true, "1 hour")
	add(1, true, "1 minute") // too young
	add(2, false, "1 hour")  // a plain download
	linked := add(3, true, "1 hour")
	insertIntent(t, db, "pub", "swarm/"+testHash+"/3", "remote_verified", "lib", true)
	if ok, err := s.Link(ctx, "pub", linked); err != nil || !ok {
		t.Fatalf("link: %t %v", ok, err)
	}
	got, err := s.OrphanSeeds(ctx)
	if err != nil || len(got) != 1 || int64(got[0].ID) != orphan || got[0].UserID != 5 || got[0].InfoHash != testHash || !got[0].KeepSeeding {
		t.Fatalf("orphans = %+v, %v", got, err)
	}
}

// One reconciler at a time: the advisory lock is exclusive across sessions
// and released on release.
func TestPGLockIsExclusive(t *testing.T) {
	db := dbtest.NewIsolatedDB(t)
	a, b := NewPGLock(db), NewPGLock(db)
	ctx := context.Background()
	release, ok, err := a.TryLock(ctx)
	if err != nil || !ok {
		t.Fatalf("first lock: %t %v", ok, err)
	}
	if _, ok, err := b.TryLock(ctx); err != nil || ok {
		t.Fatalf("second lock: %t %v, want refused", ok, err)
	}
	release()
	release2, ok, err := b.TryLock(ctx)
	if err != nil || !ok {
		t.Fatalf("lock after release: %t %v", ok, err)
	}
	release2()
}

// The seed roots include disabled destinations: their linked seeds still
// read the mount.
func TestPGIntentsSeedRoots(t *testing.T) {
	db := dbtest.NewIsolatedDB(t)
	s, err := NewPGIntents(db)
	if err != nil {
		t.Fatal(err)
	}
	insertDestination(t, db, "lib", "/mnt/gdrive/jackui", true)
	insertDestination(t, db, "off", "/mnt/off", false)
	insertDestination(t, db, "plain", "", true)
	insertDestination(t, db, "dup", "/mnt/gdrive/jackui", true)
	got, err := s.SeedRoots(context.Background())
	if err != nil || strings.Join(got, ",") != "/mnt/gdrive/jackui,/mnt/off" {
		t.Fatalf("roots = %v, %v", got, err)
	}
}

// An archived publication starts no seed (Pending skips it) and its link
// reports Archived so the reconciler parks it.
func TestPGIntentsArchived(t *testing.T) {
	db := dbtest.NewIsolatedDB(t)
	s, err := NewPGIntents(db)
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	insertDestination(t, db, "lib", "/mnt/gdrive/jackui", true)
	insertIntent(t, db, "arch", "swarm/"+testHash+"/2", "remote_verified", "lib", true)
	if _, err := db.Exec(`INSERT INTO publication_intent_archives (intent_id) VALUES ('arch')`); err != nil {
		t.Fatal(err)
	}
	if pending, err := s.Pending(ctx, ""); err != nil || len(pending) != 0 {
		t.Fatalf("pending = %+v, %v; want the archived intent skipped", pending, err)
	}
	if _, err := db.Exec(`UPDATE publication_intents SET seed_download_id = 9 WHERE id = 'arch'`); err != nil {
		t.Fatal(err)
	}
	links, err := s.Linked(ctx)
	if err != nil || len(links) != 1 || !links[0].Archived || links[0].DownloadID != 9 {
		t.Fatalf("links = %+v, %v", links, err)
	}
	if _, err := db.Exec(`DELETE FROM publication_intent_archives`); err != nil {
		t.Fatal(err)
	}
	if links, _ = s.Linked(ctx); len(links) != 1 || links[0].Archived {
		t.Fatalf("links after unarchive = %+v", links)
	}
}

// PendingTorrent lists only one owner's pending candidates of one torrent
// (hash case-insensitive), with the same filters as Pending.
func TestPGIntentsPendingTorrent(t *testing.T) {
	db := dbtest.NewIsolatedDB(t)
	s, err := NewPGIntents(db)
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	insertDestination(t, db, "lib", "/mnt/gdrive/jackui", true)
	for i, src := range []string{"swarm/" + testHash + "/0", "swarm/" + testHash + "/1", "swarm/" + strings.Repeat("cd", 20) + "/0"} {
		insertIntent(t, db, "p"+string(rune('a'+i)), src, "remote_verified", "lib", true)
	}
	insertIntent(t, db, "unverified", "swarm/"+testHash+"/2", "publishing", "lib", true)
	insertDestination(t, db, "lib2", "/mnt/gdrive/jackui", true)
	insertIntent(t, db, "foreign", "swarm/"+testHash+"/3", "remote_verified", "lib2", true)
	scope := Candidate{OwnerID: 5, SeedPath: "/mnt/gdrive/jackui", AccountID: "acct", LogicalID: "lib"}
	got, err := s.PendingTorrent(ctx, strings.ToUpper(testHash), scope)
	if err != nil || len(got) != 2 || got[0].IntentID != "pa" || got[1].IntentID != "pb" || got[1].SeedPath != "/mnt/gdrive/jackui" {
		t.Fatalf("pending torrent = %+v, %v", got, err)
	}
	if got, err := s.PendingTorrent(ctx, testHash, Candidate{OwnerID: 6, SeedPath: scope.SeedPath, AccountID: "acct", LogicalID: "lib"}); err != nil || len(got) != 0 {
		t.Fatalf("other owner = %+v, %v", got, err)
	}
	if got, err := s.PendingTorrent(ctx, testHash, Candidate{OwnerID: 5, SeedPath: "/mnt/other", AccountID: "acct", LogicalID: "lib"}); err != nil || len(got) != 0 {
		t.Fatalf("other mount = %+v, %v", got, err)
	}
}
