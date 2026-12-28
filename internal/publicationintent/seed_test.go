package publicationintent

import (
	"context"
	"database/sql"
	"errors"
	"testing"

	"github.com/lgldsilva/jackui/internal/dbtest"
)

const seedTestHash = "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"

// seedFixture creates a staged intent of owner 7 with the given source path,
// and a destination for it (an empty seedPath = not seedable).
func seedFixture(t *testing.T, db *sql.DB, id, sourcePath, seedPath string) (*Store, Intent) {
	t.Helper()
	store, err := NewPostgresStore(db)
	if err != nil {
		t.Fatal(err)
	}
	in := stagedFixture()
	in.ID, in.IdempotencyKey, in.AssetID, in.OwnerID, in.SourcePath = id, "key-"+id, "asset-"+id, 7, sourcePath
	in.DestinationID = "dest-" + id
	created, err := store.Create(context.Background(), in)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(`INSERT INTO publication_drive_destinations (account_id, logical_id, folder_id, seed_path)
	 VALUES ($1, $2, 'folder', $3)`, in.TargetAccountID, in.DestinationID, seedPath); err != nil {
		t.Fatal(err)
	}
	return store, created
}

func TestRequestSeedOnASeedableDirectPublication(t *testing.T) {
	db := dbtest.NewIsolatedDB(t)
	store, in := seedFixture(t, db, "seed-ok", "swarm/"+seedTestHash+"/2", "/mnt/gdrive/jackui")
	ctx := context.Background()
	if in.SeedRequested || in.SeedDownloadID != nil || in.SeedError != "" {
		t.Fatalf("new intent carries seed state: %+v", in)
	}
	if _, err := db.Exec(`UPDATE publication_intents SET seed_error='mount missing' WHERE id=$1`, in.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := store.RequestSeed(ctx, in.OwnerID+1, in.ID); !errors.Is(err, ErrNotFound) {
		t.Fatalf("another owner: err=%v, want ErrNotFound", err)
	}
	out, err := store.RequestSeed(ctx, in.OwnerID, in.ID)
	if err != nil {
		t.Fatal(err)
	}
	if !out.SeedRequested || out.SeedError != "" || out.Revision != in.Revision {
		t.Fatalf("requested: %+v", out)
	}
	if _, err := store.RequestSeed(ctx, in.OwnerID, in.ID); err != nil {
		t.Fatalf("second request must be idempotent: %v", err)
	}
	if _, err := store.StopSeed(ctx, in.OwnerID+1, in.ID); !errors.Is(err, ErrNotFound) {
		t.Fatalf("another owner's stop: err=%v, want ErrNotFound", err)
	}
	if _, err := db.Exec(`UPDATE publication_intents SET seed_download_id=42 WHERE id=$1`, in.ID); err != nil {
		t.Fatal(err)
	}
	stopped, err := store.StopSeed(ctx, in.OwnerID, in.ID)
	if err != nil {
		t.Fatal(err)
	}
	if stopped.SeedRequested || stopped.SeedDownloadID == nil || *stopped.SeedDownloadID != 42 {
		t.Fatalf("stopped: %+v, want not requested and the link left to the reconciler", stopped)
	}
	got, err := store.ForOwner(ctx, in.OwnerID, 10, nil)
	if err != nil || len(got) != 1 || got[0].SeedDownloadID == nil {
		t.Fatalf("ForOwner = %+v, %v", got, err)
	}
}

func TestRequestSeedRefusals(t *testing.T) {
	db := dbtest.NewIsolatedDB(t)
	ctx := context.Background()
	store, local := seedFixture(t, db, "seed-local", "torrent/"+seedTestHash+"/2", "/mnt/gdrive/jackui")
	if _, err := store.RequestSeed(ctx, local.OwnerID, local.ID); !errors.Is(err, ErrNotSwarmSource) {
		t.Fatalf("local seed source: err=%v, want ErrNotSwarmSource", err)
	}
	_, plain := seedFixture(t, db, "seed-plain", "swarm/"+seedTestHash+"/3", "")
	if _, err := store.RequestSeed(ctx, plain.OwnerID, plain.ID); !errors.Is(err, ErrNotSeedable) {
		t.Fatalf("destination without seed_path: err=%v, want ErrNotSeedable", err)
	}
	_, failed := seedFixture(t, db, "seed-failed", "swarm/"+seedTestHash+"/4", "/mnt/gdrive/jackui")
	if _, err := store.Cancel(ctx, failed.OwnerID, failed.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := store.RequestSeed(ctx, failed.OwnerID, failed.ID); !errors.Is(err, ErrConflict) {
		t.Fatalf("failed publication: err=%v, want ErrConflict", err)
	}
	if _, err := store.RequestSeed(ctx, 7, "missing"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("unknown id: err=%v, want ErrNotFound", err)
	}
	if _, err := (*Store)(nil).RequestSeed(ctx, 7, "x"); !errors.Is(err, ErrInvalid) {
		t.Fatalf("nil store: err=%v", err)
	}
	if _, err := store.StopSeed(ctx, 0, "x"); !errors.Is(err, ErrInvalid) {
		t.Fatalf("owner 0: err=%v", err)
	}
}

// A disabled destination cannot be seeded from, whatever its seed_path.
func TestRequestSeedNeedsAnEnabledDestination(t *testing.T) {
	db := dbtest.NewIsolatedDB(t)
	store, in := seedFixture(t, db, "seed-off", "swarm/"+seedTestHash+"/2", "/mnt/gdrive/jackui")
	if _, err := db.Exec(`UPDATE publication_drive_destinations SET enabled=false`); err != nil {
		t.Fatal(err)
	}
	if _, err := store.RequestSeed(context.Background(), in.OwnerID, in.ID); !errors.Is(err, ErrNotSeedable) {
		t.Fatalf("disabled destination: err=%v, want ErrNotSeedable", err)
	}
}

type fakeAuthorizer struct {
	err  error
	seen []Authorization
}

func (f *fakeAuthorizer) Authorize(_ context.Context, b Authorization) error {
	f.seen = append(f.seen, b)
	return f.err
}

// RequestSeed through SeedRequests re-checks the owner's grant for the
// intent's destination; a refused grant is ErrSeedNotGranted.
func TestSeedRequestsRecheckTheGrant(t *testing.T) {
	db := dbtest.NewIsolatedDB(t)
	store, in := seedFixture(t, db, "seed-grant", "swarm/"+seedTestHash+"/2", "/mnt/gdrive/jackui")
	ctx := context.Background()
	auth := &fakeAuthorizer{err: ErrAuthorizationRefused}
	svc := SeedRequests{Store: store, Authorizer: auth}
	if _, err := svc.RequestSeed(ctx, in.OwnerID, in.ID); !errors.Is(err, ErrSeedNotGranted) {
		t.Fatalf("refused grant: err=%v", err)
	}
	if len(auth.seen) != 1 || auth.seen[0] != (Authorization{PrincipalID: in.OwnerID, DestinationID: in.DestinationID, AccountID: in.TargetAccountID}) {
		t.Fatalf("authorized %+v", auth.seen)
	}
	if _, err := svc.RequestSeed(ctx, in.OwnerID+1, in.ID); !errors.Is(err, ErrNotFound) || len(auth.seen) != 1 {
		t.Fatalf("another owner: err=%v (must not reach the authorizer)", err)
	}
	auth.err = nil
	out, err := svc.RequestSeed(ctx, in.OwnerID, in.ID)
	if err != nil || !out.SeedRequested {
		t.Fatalf("granted: %+v %v", out, err)
	}
	if out, err := svc.StopSeed(ctx, in.OwnerID, in.ID); err != nil || out.SeedRequested {
		t.Fatalf("stop: %+v %v", out, err)
	}
}
