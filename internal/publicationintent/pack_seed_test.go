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
	if _, err := store.db.Exec(`INSERT INTO downloads(user_id,info_hash,file_index,file_path,file_size,name,magnet)
		VALUES(5,upper($1),0,'',1,'n','magnet:?tr=udp://old.example:80')`, k.InfoHash); err != nil {
		t.Fatal(err)
	}
	if got, err := store.TrackerDomains(ctx, 5, []string{k.InfoHash}); err != nil || len(got) != 1 || len(got[k.InfoHash]) != 2 {
		t.Fatalf("with an upper-case download row: %v %v", got, err)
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

func TestPackSeedOrdersRejectInvalidRequests(t *testing.T) {
	store, key, _ := packFixture(t)
	ctx := context.Background()
	auth := &fakeAuthorizer{}
	service := SeedRequests{Store: store, Authorizer: auth}
	check := func(owner int64, k PackKey, want error) {
		t.Helper()
		if _, err := service.SetPackSeed(ctx, owner, k, true); !errors.Is(err, want) {
			t.Fatalf("owner %d, got %v want %v", owner, err, want)
		}
	}
	check(0, key, ErrInvalid)
	check(5, PackKey{}, ErrInvalid)
	check(12345, key, ErrNotFound)
	auth.err = ErrAuthorizationRefused
	check(5, key, ErrSeedNotGranted)
	auth.err = context.Canceled
	check(5, key, context.Canceled)
	batch, err := store.BeginSeedBatch(ctx, 5, key)
	if err != nil {
		t.Fatal(err)
	}
	if err := service.RequestBatchSeed(ctx, batch, "invalid"); !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
	service.Authorizer = nil
	check(5, key, ErrSeedNotGranted)
	if err := service.RequestBatchSeed(ctx, batch, "invalid"); !errors.Is(err, ErrInvalid) {
		t.Fatal(err)
	}
	// A withdrawn grant may not prevent stopping.
	if _, err := service.SetPackSeed(ctx, 5, key, false); err != nil {
		t.Fatal(err)
	}
}

func TestPackSeedOrdersDatabaseUnavailable(t *testing.T) {
	store, key, _ := packFixture(t)
	service := SeedRequests{Store: store, Authorizer: &fakeAuthorizer{}}
	active := context.Background()
	batch, err := store.BeginSeedBatch(active, 5, key)
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(active)
	cancel()
	if _, err := store.BeginSeedBatch(ctx, 5, key); !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
	if _, err := service.SetPackSeed(ctx, 5, key, true); !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
	if err := service.RequestBatchSeed(ctx, batch, "id"); !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
	if _, err := store.TrackerDomains(ctx, 5, []string{key.InfoHash}); !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
	if got, err := store.TrackerDomains(ctx, 5, nil); got != nil || err != nil {
		t.Fatal(got, err)
	}
	if err := store.RememberTrackers(ctx, 5, key.InfoHash, "invalid"); err != nil {
		t.Fatal(err)
	}
}

func TestPackSeedOrdersTransactionFailures(t *testing.T) {
	store, k, intents := packFixture(t)
	ctx := context.Background()
	svc := SeedRequests{Store: store, Authorizer: &fakeAuthorizer{}}
	exec := func(q string) {
		t.Helper()
		if _, err := store.db.Exec(q); err != nil {
			t.Fatal(err)
		}
	}
	exec("INSERT INTO users(id,username,password_hash,role,status) VALUES(5,'seedtest','x','user','active')")
	exec("INSERT INTO publication_drive_destinations(account_id,logical_id,folder_id,seed_path) VALUES('a','l','folder','')")
	exec("INSERT INTO publication_drive_grants(user_id,account_id,logical_id) VALUES(5,'a','l')")
	if _, err := svc.SetPackSeed(ctx, 5, k, true); !errors.Is(err, ErrNotSeedable) {
		t.Fatal(err)
	}
	exec("UPDATE publication_drive_destinations SET seed_path='/drive'")
	var empty *BatchSeedOrder
	if empty.Context(ctx) != ctx {
		t.Fatal("empty batch changed context")
	}
	batch, err := store.BeginSeedBatch(ctx, 5, k)
	if err != nil {
		t.Fatal(err)
	}
	inherit := func(wantError bool) {
		t.Helper()
		tx, err := store.db.BeginTx(ctx, nil)
		if err != nil {
			t.Fatal(err)
		}
		defer func() { _ = tx.Rollback() }()
		if err = inheritOrder(batch.Context(ctx), tx, []string{intents[5].ID}); (err != nil) != wantError {
			t.Fatalf("inherit: %v", err)
		}
	}
	inherit(false)
	if _, err = svc.SetPackSeed(ctx, 5, k, false); err != nil {
		t.Fatal(err)
	}
	batch, err = store.BeginSeedBatch(ctx, 5, k)
	if err != nil {
		t.Fatal(err)
	}
	inherit(false)
	exec("ALTER TABLE publication_intents ADD CONSTRAINT refuse_seed CHECK (NOT seed_requested) NOT VALID")
	if _, err = svc.SetPackSeed(ctx, 5, k, true); err == nil {
		t.Fatal("accepted blocked update")
	}
	if err = svc.RequestBatchSeed(ctx, batch, intents[5].ID); err == nil {
		t.Fatal("accepted blocked row")
	}
	after, err := store.BeginSeedBatch(ctx, 5, k)
	if err != nil || after.order.Generation != batch.order.Generation {
		t.Fatal("failed update committed an order")
	}
	exec("ALTER TABLE publication_pack_seed_orders RENAME TO unavailable_orders")
	inherit(true)
	if _, err = svc.SetPackSeed(ctx, 5, k, false); err == nil {
		t.Fatal("missing order table ignored")
	}
	exec("ALTER TABLE publication_drive_grants RENAME TO unavailable_grants")
	if _, err = svc.SetPackSeed(ctx, 5, k, false); err == nil {
		t.Fatal("missing grants table ignored")
	}
}
