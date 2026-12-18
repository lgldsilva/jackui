package publicationintent

import (
	"context"
	"errors"
	"testing"
)

func TestPackSeedOrders(t *testing.T) {
	store, k, ins := packFixture(t)
	ctx := context.Background()
	svc := SeedRequests{Store: store, Authorizer: &fakeAuthorizer{}}
	for _, q := range []string{
		`INSERT INTO users(id,username,password_hash,role,status) VALUES(5,'seedtest','x','user','active')`,
		`INSERT INTO publication_drive_destinations(account_id,logical_id,folder_id,seed_path) VALUES('a','l','folder','/drive')`,
		`INSERT INTO publication_drive_grants(user_id,account_id,logical_id) VALUES(5,'a','l')`,
	} {
		if _, err := store.db.Exec(q); err != nil {
			t.Fatal(err)
		}
	}
	if err := store.RememberTrackers(ctx, 5, k.InfoHash, "magnet:?tr=https://user:pass@HOST.example/path&tr=udp://host.example:80/announce"); err != nil {
		t.Fatal(err)
	}
	for _, owner := range []int64{5, 6} {
		got, err := store.TrackerDomains(ctx, owner, []string{k.InfoHash})
		if err != nil || (owner == 6 && len(got) != 0) || (owner == 5 && (len(got[k.InfoHash]) != 1 || got[k.InfoHash][0] != "host.example")) {
			t.Fatal(got, err)
		}
	}
	batch, err := store.BeginSeedBatch(ctx, 5, k)
	if err != nil {
		t.Fatal(err)
	}
	if n, err := svc.SetPackSeed(ctx, 5, k, true); err != nil || n != 2 {
		t.Fatalf("start %d %v", n, err)
	}
	if n, err := svc.SetPackSeed(ctx, 5, k, true); err != nil || n != 0 {
		t.Fatalf("repeat %d %v", n, err)
	}
	if _, err := svc.SetPackSeed(ctx, 9, k, true); !errors.Is(err, ErrSeedNotGranted) {
		t.Fatal(err)
	}
	chunk := make([]Intent, MaxCreateMany)
	for i := range chunk {
		chunk[i] = packIntent(5, packHash, i+10, "a", "l")
	}
	if _, err := store.CreateMany(batch.Context(ctx), chunk); err != nil {
		t.Fatal(err)
	}
	if n, err := svc.SetPackSeed(ctx, 5, k, false); err != nil || n != MaxCreateMany+2 {
		t.Fatalf("stop %d %v", n, err)
	}
	if err := svc.RequestBatchSeed(ctx, batch, ins[5].ID); err != nil {
		t.Fatal(err)
	}
	if got, err := store.Get(ctx, ins[5].ID); err != nil || got.SeedRequested {
		t.Fatalf("stale callback %v", err)
	}
	if _, err := store.Create(batch.Context(ctx), packIntent(5, packHash, 300, "a", "l")); err != nil {
		t.Fatal(err)
	}
	if n, err := svc.SetPackSeed(ctx, 5, k, false); err != nil || n != 0 {
		t.Fatalf("repeat stop %d %v", n, err)
	}
}
