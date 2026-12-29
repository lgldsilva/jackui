package publicationintent

import (
	"context"
	"testing"

	"github.com/lgldsilva/jackui/internal/dbtest"
)

// Two users publish the same torrent to a private destination: each one's pack
// tells its own reason and its own name, without the folder it lives in.
func TestPrivatePackReasonIsItsOwners(t *testing.T) {
	store := newPackStore(t)
	ctx := context.Background()
	dbtest.SeedUsers(t, store.db, 5, 6, 7)
	if _, err := store.db.Exec(`INSERT INTO publication_drive_destinations (account_id, logical_id, folder_id, seed_path, per_user)
	 VALUES ('acct', 'priv', 'private-folder', '/mnt/gdrive/private', true)`); err != nil {
		t.Fatal(err)
	}
	reasons := map[int64]string{5: "reason of five", 6: "reason of six"}
	for owner, user := range map[int64]string{5: "testuser5", 6: "testuser6"} {
		in := packIntent(owner, packHash, 0, "acct", "priv")
		in.RemoteDir = user + "/" + in.RemoteDir
		if _, err := store.CreateMany(ctx, []Intent{in}); err != nil {
			t.Fatal(err)
		}
		if _, err := store.db.Exec(`UPDATE publication_intents SET seed_requested=true, seed_error=$2 WHERE id=$1`, in.ID, reasons[owner]); err != nil {
			t.Fatal(err)
		}
	}
	for owner, reason := range reasons {
		packs, err := store.Packs(ctx, owner, MaxPacks, nil)
		if err != nil || len(packs) != 1 {
			t.Fatalf("owner %d: packs = %+v, %v", owner, packs, err)
		}
		if p := packs[0]; p.Total != 1 || p.SeedReason != reason || p.Folder != "Big Pack ["+packHash[:8]+"]" {
			t.Errorf("owner %d: pack = %+v", owner, p)
		}
	}
	if packs, err := store.Packs(ctx, 7, MaxPacks, nil); err != nil || len(packs) != 0 {
		t.Fatalf("a user with no pack sees %+v, %v", packs, err)
	}
}
