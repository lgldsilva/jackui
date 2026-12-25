package publicationseed

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/anacrolix/torrent/metainfo"

	"github.com/lgldsilva/jackui/internal/dbtest"
	"github.com/lgldsilva/jackui/internal/push"
)

// In a private destination (per_user) every pack lives under its owner's
// folder. The alert of a stalled seed goes to that owner alone, and names
// neither the folder nor anything of another user's, even when both published
// the same torrent.
func TestStallAlertStaysWithTheOwnerOfAPrivateFolder(t *testing.T) {
	db := dbtest.NewIsolatedDB(t)
	dbtest.SeedUsers(t, db, 5, 6, 7) // 7 has nothing there
	intents, err := NewPGIntents(db)
	if err != nil {
		t.Fatal(err)
	}
	store, err := push.New(db)
	if err != nil {
		t.Fatal(err)
	}
	sender, err := push.NewSender(store)
	if err != nil {
		t.Fatal(err)
	}
	insertDestination(t, db, "common", "/mnt/gdrive/common", true)
	execSQL(t, db, `INSERT INTO publication_drive_destinations (account_id, logical_id, folder_id, seed_path, per_user)
	 VALUES ('acct', 'priv', 'private-folder', '/mnt/gdrive/private', true)`)
	// Inserted in the common destination, then moved whole: the helper knows
	// neither owners nor folders.
	put := func(id string, owner int64, hash, dir, name, reason string) {
		t.Helper()
		insertIntent(t, db, id, "swarm/"+hash+"/0", "remote_verified", "common", true)
		execSQL(t, db, `UPDATE publication_intents SET owner_id=$2, destination_id='priv', remote_dir=$3, display_name=$4, seed_error=$5 WHERE id=$1`,
			id, owner, dir, name, reason)
	}
	shared, only5, only6 := strings.Repeat("a1", 20), strings.Repeat("b2", 20), strings.Repeat("c3", 20)
	put("shared-5", 5, shared, "testuser5/Shared [a1a1a1a1]", "x.mkv", errMissing.Error())
	put("shared-6", 6, shared, "testuser6/Shared [a1a1a1a1]", "x.mkv", errSize.Error())
	put("only-5", 5, only5, "testuser5/Five [b2b2b2b2]/Season 1", "five.mkv", errMissing.Error())
	put("only-6", 6, only6, "testuser6", "six.mkv", errSize.Error()) // a single file

	now := time.Now()
	watch := &StallWatch{List: intents.Stalled, Notify: sender}
	matches := func(metainfo.Hash) bool { return true }
	for _, at := range []time.Time{now, now.Add(DefaultStallAfter)} {
		watch.check(context.Background(), at, matches)
	}

	for user, want := range map[int]struct{ has, not []string }{
		5: {[]string{"Shared [a1a1a1a1]", "Five [b2b2b2b2]", errMissing.Error()}, []string{"six.mkv", "c3c3c3c3", errSize.Error()}},
		6: {[]string{"Shared [a1a1a1a1]", "six.mkv [c3c3c3c3]", errSize.Error()}, []string{"Five", "b2b2b2b2", errMissing.Error()}},
	} {
		feed, err := store.Notifications(context.Background(), user, 10)
		if err != nil || len(feed) != 1 {
			t.Fatalf("user %d: feed = %+v, %v; want one alert", user, feed, err)
		}
		text := feed[0].Title + "\n" + feed[0].Body
		for _, s := range want.has {
			if !strings.Contains(text, s) {
				t.Errorf("user %d: alert without %q: %s", user, s, text)
			}
		}
		for _, s := range append(want.not, "testuser", "/mnt/") {
			if strings.Contains(text, s) {
				t.Errorf("user %d: alert tells %q: %s", user, s, text)
			}
		}
	}
	if feed, err := store.Notifications(context.Background(), 7, 10); err != nil || len(feed) != 0 {
		t.Fatalf("a user with no pack was told %+v, %v", feed, err)
	}
}
