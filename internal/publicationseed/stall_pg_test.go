package publicationseed

import (
	"context"
	"database/sql"
	"slices"
	"strings"
	"testing"

	"github.com/lgldsilva/jackui/internal/dbtest"
)

func execSQL(t *testing.T, db *sql.DB, q string, args ...any) {
	t.Helper()
	if _, err := db.Exec(q, args...); err != nil {
		t.Fatalf("%s: %v", q, err)
	}
}

func TestPGStalledListsOnlyTorrentsThatSeedNothing(t *testing.T) {
	db := dbtest.NewIsolatedDB(t)
	dbtest.SeedUsers(t, db, 5)
	s, err := NewPGIntents(db)
	if err != nil {
		t.Fatal(err)
	}
	insertDestination(t, db, "lib", "/mnt/gdrive/jackui", true)
	hash := func(b string) string { return strings.Repeat(b, 20) }
	put := func(id, h, state, reason string, linked bool) {
		t.Helper()
		insertIntent(t, db, id, "swarm/"+h+"/"+id[len(id)-1:], state, "lib", true)
		var row any
		if linked {
			row = 100
		}
		execSQL(t, db, `UPDATE publication_intents SET seed_error=$2, seed_download_id=$3 WHERE id=$1`, id, reason, row)
	}
	incomplete, mount := errPackIncomplete.Error(), errMountUnavailable.Error()
	// Stalled pack: the empty file's reason is not the pack's.
	put("stalled-0", hash("a1"), "remote_verified", errEmptyFile.Error(), false)
	put("stalled-1", hash("a1"), "remote_verified", incomplete, false)
	execSQL(t, db, `UPDATE publication_intents SET remote_dir='sub/Pack [a1a1a1a1]/x' WHERE id LIKE 'stalled-%'`)
	execSQL(t, db, `INSERT INTO publication_tracker_domains(owner_id,info_hash,domain) VALUES (5,$1,'b.example'),(5,$1,'a.example')`, hash("a1"))
	// Linked, but the mount is gone.
	put("mount-0", hash("a2"), "remote_verified", mount, true)
	// Not stalled: seeding beside an empty file, uploading, archived, no
	// reason yet, only empty files, request withdrawn.
	put("seeding-0", hash("b1"), "remote_verified", errEmptyFile.Error(), false)
	put("seeding-1", hash("b1"), "remote_verified", "", true)
	put("uploading-0", hash("b2"), "remote_verified", incomplete, false)
	put("uploading-1", hash("b2"), "staged", "", false)
	put("archived-0", hash("b3"), "remote_verified", incomplete, false)
	execSQL(t, db, `INSERT INTO publication_intent_archives(intent_id) VALUES ('archived-0')`)
	put("fresh-0", hash("b4"), "remote_verified", "", false)
	put("empty-0", hash("b5"), "remote_verified", errEmptyFile.Error(), false)
	put("withdrawn-0", hash("b6"), "remote_verified", incomplete, false)
	execSQL(t, db, `UPDATE publication_intents SET seed_requested=false WHERE id='withdrawn-0'`)

	got, err := s.Stalled(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 2 {
		t.Fatalf("stalled = %+v, want two", got)
	}
	pack, single := got[0], got[1]
	if pack.OwnerID != 5 || pack.InfoHash != hash("a1") || pack.AccountID != "acct" || pack.LogicalID != "lib" ||
		pack.Name != "Pack [a1a1a1a1]" || pack.Reason != incomplete || !slices.Equal(pack.Domains, []string{"a.example", "b.example"}) {
		t.Fatalf("pack = %+v", pack)
	}
	if single.InfoHash != hash("a2") || single.Name != "movie.mkv" || single.Reason != mount || single.Domains != nil {
		t.Fatalf("single = %+v", single)
	}
}
