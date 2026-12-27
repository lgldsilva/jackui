package publicationintent

import (
	"testing"

	"github.com/lgldsilva/jackui/internal/dbtest"
)

func TestGoalCancel(t *testing.T) {
	db := dbtest.NewDB(t)
	dbtest.SeedUsers(t, db, 7)
	s, in := seedFixture(t, db, "goal-test", "swarm/"+seedTestHash+"/2", "")
	if _, err := db.Exec("INSERT INTO publication_tracker_domains VALUES(7,$1,'amigos-share.club')", seedTestHash); err != nil {
		t.Fatal(err)
	}
	if _, err := s.CancelSample(t.Context(), 7, in.ID, 1); err != nil {
		t.Fatal(err)
	}
	var ok bool
	if err := db.QueryRow("SELECT eligible=1 AND removed_at IS NOT NULL AND octet_length(progress)=13 FROM seed_goals").Scan(&ok); err != nil || !ok {
		t.Fatal(err, ok)
	}
}

func TestGoalDirectVerification(t *testing.T) {
	db := dbtest.NewIsolatedDB(t)
	dbtest.SeedUsers(t, db, 7)
	if _, err := db.Exec("INSERT INTO publication_tracker_domains VALUES(7,$1,'amigos-share.club')", seedTestHash); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec("INSERT INTO seed_goals(user_id,info_hash,selected,selected_bytes,seeded_seconds,eligible,met_at) VALUES(7,$1,'{0}',20,273600,2,now())", seedTestHash); err != nil {
		t.Fatal(err)
	}
	in := torrentFixture("goal-verification")
	in.SourcePath = "swarm/" + seedTestHash + "/2"
	s, _, verified, _, _ := verifyFixture(t, db, in)
	check := func() {
		t.Helper()
		var ok bool
		if err := db.QueryRow("SELECT generation=2 AND seeded_seconds=0 AND met_at IS NULL AND eligible=2 AND selected='{0,2}' AND reason='seed_not_requested' FROM seed_goals").Scan(&ok); err != nil || !ok {
			t.Fatal(err, ok)
		}
	}
	check()
	if _, err := s.StopSeed(t.Context(), 7, verified.ID); err != nil {
		t.Fatal(err)
	}
	check()
}
