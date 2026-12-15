package publicationseed

import (
	"context"
	"path/filepath"
	"testing"

	"github.com/lgldsilva/jackui/internal/dbtest"
	"github.com/lgldsilva/jackui/internal/downloads"
	"github.com/lgldsilva/jackui/internal/publicationintent"
)

// End to end on Postgres: a linked Drive seed is live; archiving the
// publication (the real store's CTE) archives the seed row and the next tick
// parks the seed, keeping row, link and request; unarchiving brings it back
// and the next tick re-activates it.
func TestPGArchiveParkUnarchiveReactivates(t *testing.T) {
	db := dbtest.NewIsolatedDB(t)
	dbtest.SeedUsers(t, db, 5)
	ctx := context.Background()
	intents, err := NewPGIntents(db)
	if err != nil {
		t.Fatal(err)
	}
	dls, err := downloads.New(db)
	if err != nil {
		t.Fatal(err)
	}
	pubs, err := publicationintent.NewPostgresStore(db)
	if err != nil {
		t.Fatal(err)
	}
	root := driveCopy(t, 5)
	insertDestination(t, db, "lib", root, true)
	grantLib(t, db)
	insertIntent(t, db, "pub", "swarm/"+testHash+"/0", "remote_verified", "lib", true)
	row, err := dls.CreateSeedingFromFile(ctx, downloads.Download{UserID: 5, InfoHash: testHash, FileIndex: 0,
		FilePath: filepath.Join(root, "movie.mkv"), FileSize: 5, Name: "movie.mkv", Magnet: "magnet:?xt=urn:btih:" + testHash})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(`UPDATE publication_intents SET seed_download_id = $1 WHERE id = 'pub'`, row.ID); err != nil {
		t.Fatal(err)
	}
	sd := newFakeSeeder()
	r := &Reconciler{Intents: intents, Downloads: dls, Seeder: sd}
	h := hashOf(t)
	tick := func() { r.Tick(ctx); r.wg.Wait() }

	tick()
	if !sd.pinned[h] {
		t.Fatal("a live linked seed must be pinned")
	}
	if _, err := pubs.Archive(ctx, 5, "pub"); err != nil {
		t.Fatal(err)
	}
	tick()
	tick()
	if sd.pinned[h] || sd.dropSeed != 1 {
		t.Fatalf("pinned=%v dropSeed=%d, want the archived seed parked once", sd.pinned[h], sd.dropSeed)
	}
	if got, err := dls.Get(ctx, 5, row.ID); err != nil || got == nil || !got.Archived() || !got.KeepSeeding {
		t.Fatalf("seed row = %+v, %v; want it kept and archived", got, err)
	}
	links, err := intents.Linked(ctx)
	if err != nil || len(links) != 1 || !links[0].Requested || links[0].DownloadID != int64(row.ID) {
		t.Fatalf("links = %+v, %v; want the link and request kept", links, err)
	}

	// The park's DropSeed took the torrent out of the client (the fake
	// refuses it, so mirror the drop: no longer on its relocated storage).
	sd.mu.Lock()
	sd.relocated[h] = false
	sd.mu.Unlock()
	ensured := len(sd.ensured)
	if _, err := pubs.Unarchive(ctx, 5, "pub"); err != nil {
		t.Fatal(err)
	}
	tick()
	if !sd.pinned[h] || len(sd.ensured) <= ensured {
		t.Fatalf("pinned=%v ensured=%d (was %d), want the seed re-activated", sd.pinned[h], len(sd.ensured), ensured)
	}
}
