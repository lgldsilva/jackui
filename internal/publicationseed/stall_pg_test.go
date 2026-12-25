package publicationseed

import (
	"context"
	"database/sql"
	"slices"
	"strconv"
	"strings"
	"testing"

	"github.com/lgldsilva/jackui/internal/dbtest"
	"github.com/lgldsilva/jackui/internal/downloads"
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
			n, _ := strconv.ParseInt(h[:2], 16, 64)
			row = n // a torrent's own downloads row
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
	// Linked, and the activation failed: only one link carries the reason.
	put("active-0", hash("a3"), "remote_verified", errInUse.Error(), true)
	put("active-1", hash("a3"), "remote_verified", "", true)
	// The owner downloaded only one of its two files.
	put("part-0", hash("a4"), "remote_verified", errOwnDownload.Error(), false)
	put("part-1", hash("a4"), "remote_verified", incomplete, false)
	ownRow := func(h string, idx int) {
		t.Helper()
		execSQL(t, db, `INSERT INTO downloads(user_id,info_hash,file_index,magnet,name,file_path,file_size,status) VALUES (5,$1,$2,'','n','p',5,'completed')`, h, idx)
	}
	ownRow(hash("a4"), 0)
	// Seeding another way: from another destination, or from the owner's own
	// complete downloads (whole torrent, or file by file).
	insertDestination(t, db, "lib2", "/mnt/other", true)
	put("dest-0", hash("c1"), "remote_verified", "", true)
	insertIntent(t, db, "other-0", "swarm/"+hash("c1")+"/0", "remote_verified", "lib2", true)
	execSQL(t, db, `UPDATE publication_intents SET seed_error='refused' WHERE id='other-0'`)
	put("whole-0", hash("c2"), "remote_verified", errOwnDownload.Error(), false)
	ownRow(hash("c2"), downloads.FileIndexWholeTorrent)
	put("byfile-0", hash("c3"), "remote_verified", errOwnDownload.Error(), false)
	ownRow(hash("c3"), 0)
	put("byfile-1", hash("c3"), "remote_verified", errEmptyFile.Error(), false)
	// Linked from two destinations to the same row: the activation failed, and
	// only one of the links says so.
	put("twice-0", hash("a5"), "remote_verified", errInUse.Error(), true)
	insertIntent(t, db, "twin-0", "swarm/"+hash("a5")+"/0", "remote_verified", "lib2", true)
	execSQL(t, db, `UPDATE publication_intents SET seed_download_id=165 WHERE id IN ('twice-0','twin-0')`)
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
	if len(got) != 5 {
		t.Fatalf("stalled = %+v, want five", got)
	}
	pack, single := got[0], got[1]
	if pack.OwnerID != 5 || pack.InfoHash != hash("a1") || pack.AccountID != "acct" || pack.LogicalID != "lib" ||
		pack.Name != "Pack [a1a1a1a1]" || pack.Reason != incomplete || !slices.Equal(pack.Domains, []string{"a.example", "b.example"}) {
		t.Fatalf("pack = %+v", pack)
	}
	if single.InfoHash != hash("a2") || single.Name != "movie.mkv" || single.Reason != mount || single.Domains != nil {
		t.Fatalf("single = %+v", single)
	}
	if got[2].InfoHash != hash("a3") || got[2].Reason != errInUse.Error() || got[3].InfoHash != hash("a4") ||
		got[4].InfoHash != hash("a5") || got[4].LogicalID != "lib" {
		t.Fatalf("activation and partial download = %+v", got[2:])
	}
}

// A linked pack whose activation fails keeps a reason on one link only: that
// is all the watch has to tell the pack stopped.
func TestFailedPackActivationLeavesAReason(t *testing.T) {
	for name, fail := range map[string]func(*fakeSeeder){
		"add fails": func(f *fakeSeeder) { f.ensureErr = sql.ErrConnDone },
		"in use":    func(f *fakeSeeder) { f.relocate = false },
	} {
		r, in, _, sd := linkedPack(t)
		sd.relocated[hashOf(t)] = false
		fail(sd)
		for range 3 {
			tick(r)
		}
		n := 0
		for _, reason := range in.errsSnapshot() {
			if reason != "" {
				n++
			}
		}
		if n == 0 {
			t.Fatalf("%s: no reason recorded", name)
		}
	}
}
