package publicationintent

import (
	"github.com/lgldsilva/jackui/internal/dbtest"
	"testing"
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
