package publicationintent

import (
	"context"
	"database/sql"
	"errors"
	"testing"

	"github.com/lgldsilva/jackui/internal/dbtest"
)

// insertSeedRow adds a downloads row of user 7 (keep_seeding or not) and
// returns its id.
func insertSeedRow(t *testing.T, db *sql.DB, fileIndex int, keep bool) int64 {
	t.Helper()
	var id int64
	err := db.QueryRow(`INSERT INTO downloads (user_id, info_hash, file_index, file_path, file_size, name, magnet, status, keep_seeding)
	 VALUES (7, $1, $2, '/mnt/gdrive/x.mkv', 10, 'x.mkv', 'magnet:?xt=urn:btih:'||$1, 'completed', $3) RETURNING id`, seedTestHash, fileIndex, keep).Scan(&id)
	if err != nil {
		t.Fatal(err)
	}
	return id
}

func downloadArchived(t *testing.T, db *sql.DB, id int64) bool {
	t.Helper()
	var archived bool
	if err := db.QueryRow(`SELECT archived_at IS NOT NULL FROM downloads WHERE id=$1`, id).Scan(&archived); err != nil {
		t.Fatal(err)
	}
	return archived
}

// Archive is owner-scoped and idempotent, never writes the intent row, and
// carries the linked kept Drive seed row along; Unarchive undoes both.
func TestArchiveIntent(t *testing.T) {
	db := dbtest.NewIsolatedDB(t)
	dbtest.SeedUsers(t, db, 7)
	store, in := seedFixture(t, db, "arch-1", "swarm/"+seedTestHash+"/0", "/mnt/gdrive/jackui")
	ctx := context.Background()
	seedRow := insertSeedRow(t, db, 0, true)
	if _, err := db.Exec(`UPDATE publication_intents SET seed_requested=true, seed_download_id=$2 WHERE id=$1`, in.ID, seedRow); err != nil {
		t.Fatal(err)
	}
	before, err := store.Get(ctx, in.ID)
	if err != nil {
		t.Fatal(err)
	}

	if _, err := store.Archive(ctx, in.OwnerID+1, in.ID); !errors.Is(err, ErrNotFound) {
		t.Fatalf("another owner: err=%v, want ErrNotFound", err)
	}
	if downloadArchived(t, db, seedRow) {
		t.Fatal("another owner's archive must not touch the seed row")
	}
	out, err := store.Archive(ctx, in.OwnerID, in.ID)
	if err != nil {
		t.Fatal(err)
	}
	if !out.Archived() || !out.SeedRequested || out.Revision != before.Revision || out.State != before.State ||
		!out.UpdatedAt.Equal(before.UpdatedAt) {
		t.Fatalf("archived = %+v, want only the archive mark (before %+v)", out, before)
	}
	if !downloadArchived(t, db, seedRow) {
		t.Fatal("the linked kept seed row must be archived with the publication")
	}
	again, err := store.Archive(ctx, in.OwnerID, in.ID)
	if err != nil || !again.ArchivedAt.Equal(*out.ArchivedAt) {
		t.Fatalf("re-archive = %+v, %v; want the first archived_at kept", again.ArchivedAt, err)
	}
	list, err := store.ForOwner(ctx, in.OwnerID, 10, nil)
	if err != nil || len(list) != 1 || !list[0].Archived() {
		t.Fatalf("ForOwner = %+v, %v", list, err)
	}

	back, err := store.Unarchive(ctx, in.OwnerID, in.ID)
	if err != nil || back.Archived() || !back.SeedRequested {
		t.Fatalf("unarchive = %+v, %v", back, err)
	}
	if downloadArchived(t, db, seedRow) {
		t.Fatal("unarchive must bring the kept seed row back")
	}
	if _, err := store.Unarchive(ctx, in.OwnerID, in.ID); err != nil {
		t.Fatalf("unarchive must be idempotent: %v", err)
	}
	if _, err := store.Unarchive(ctx, in.OwnerID, "missing"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("missing: err=%v", err)
	}
}

// Only a kept seed row follows the publication: the owner's own download
// linked by hand is never archived implicitly.
func TestArchiveIntentLeavesOwnDownloads(t *testing.T) {
	db := dbtest.NewIsolatedDB(t)
	dbtest.SeedUsers(t, db, 7)
	store, in := seedFixture(t, db, "arch-own", "swarm/"+seedTestHash+"/1", "/mnt/gdrive/jackui")
	own := insertSeedRow(t, db, 1, false)
	if _, err := db.Exec(`UPDATE publication_intents SET seed_download_id=$2 WHERE id=$1`, in.ID, own); err != nil {
		t.Fatal(err)
	}
	if _, err := store.Archive(context.Background(), in.OwnerID, in.ID); err != nil {
		t.Fatal(err)
	}
	if downloadArchived(t, db, own) {
		t.Fatal("a non-kept download must not be archived with the publication")
	}
}

// An intent whose lease names a node instance that no longer exists cannot
// be UPDATEd (node fence, JKN01) — archiving it must still work.
func TestArchiveIntentWithAStaleLease(t *testing.T) {
	db := dbtest.NewIsolatedDB(t)
	store, in := seedFixture(t, db, "arch-lease", "swarm/"+seedTestHash+"/2", "/mnt/gdrive/jackui")
	ctx := context.Background()
	for _, q := range []string{
		`ALTER TABLE publication_intents DISABLE TRIGGER trg_publication_intents_node_fence`,
		`UPDATE publication_intents SET state='publishing', lease_owner='dead-worker', lease_expires_at=now()-interval '1 hour',
		  lease_node_instance='gone', lease_node_epoch=1, fencing_token=fencing_token+1 WHERE id='` + in.ID + `'`,
		`ALTER TABLE publication_intents ENABLE TRIGGER trg_publication_intents_node_fence`,
	} {
		if _, err := db.Exec(q); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := store.StopSeed(ctx, in.OwnerID, in.ID); !errors.Is(err, ErrLeaseLost) {
		t.Fatalf("precondition: an intent UPDATE must trip the fence, got %v", err)
	}
	out, err := store.Archive(ctx, in.OwnerID, in.ID)
	if err != nil || !out.Archived() || out.Lease == nil {
		t.Fatalf("archive under a stale lease = %+v, %v", out, err)
	}
	if _, err := store.Unarchive(ctx, in.OwnerID, in.ID); err != nil {
		t.Fatalf("unarchive under a stale lease: %v", err)
	}
}

func TestArchiveIntentRejectsInvalidInput(t *testing.T) {
	var nilStore *Store
	if _, err := nilStore.Archive(context.Background(), 7, "x"); !errors.Is(err, ErrInvalid) {
		t.Fatalf("nil store: %v", err)
	}
	db := dbtest.NewIsolatedDB(t)
	store, err := NewPostgresStore(db)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := store.Unarchive(context.Background(), 0, "x"); !errors.Is(err, ErrInvalid) {
		t.Fatalf("owner 0: %v", err)
	}
	if _, err := store.Archive(context.Background(), 7, ""); !errors.Is(err, ErrInvalid) {
		t.Fatalf("empty id: %v", err)
	}
}

// Every owner response carries the archive mark, not only the list and the
// archive routes: a seed request/withdrawal on an archived publication must
// not read back as unarchived (and "seeding").
func TestSeedResponsesCarryTheArchive(t *testing.T) {
	db := dbtest.NewIsolatedDB(t)
	dbtest.SeedUsers(t, db, 7)
	store, in := seedFixture(t, db, "arch-seed", "swarm/"+seedTestHash+"/0", "/mnt/gdrive/jackui")
	ctx := context.Background()
	if _, err := store.Archive(ctx, in.OwnerID, in.ID); err != nil {
		t.Fatal(err)
	}
	stopped, err := store.StopSeed(ctx, in.OwnerID, in.ID)
	if err != nil || !stopped.Archived() {
		t.Fatalf("StopSeed = %+v, %v; want the archive mark", stopped.ArchivedAt, err)
	}
	requested, err := store.RequestSeed(ctx, in.OwnerID, in.ID)
	if err != nil || !requested.Archived() {
		t.Fatalf("RequestSeed = %+v, %v; want the archive mark", requested.ArchivedAt, err)
	}
}
