package publicationseed

import (
	"strings"
	"testing"

	"github.com/lgldsilva/jackui/internal/dbtest"
)

func TestGoalStallHandoff(t *testing.T) {
	db := dbtest.NewDB(t)
	dbtest.SeedUsers(t, db, 5)
	ctx := t.Context()
	h := strings.Repeat("a", 40)
	insertIntent(t, db, "one", "swarm/"+h+"/1", "remote_verified", "lib", true)
	execSQL(t, db, "UPDATE publication_intents SET seed_error='missing'")
	s, err := NewPGIntents(db)
	if err != nil {
		t.Fatal(err)
	}
	due, err := s.Stalled(ctx)
	if err != nil || len(due) != 1 {
		t.Fatal(err, due)
	}
	execSQL(t, db, "INSERT INTO seed_goals(user_id,info_hash,eligible) VALUES(5,$1,2)", h)
	after, err := s.Stalled(ctx)
	if err != nil || len(after) != 0 {
		t.Fatal(err, after)
	}
	sent, err := s.CommitStall(ctx, due, 3)
	if err != nil || len(sent) != 0 {
		t.Fatal(err, sent)
	}
	execSQL(t, db, "UPDATE seed_goals SET met_at=now()")
	sent, err = s.CommitStall(ctx, due, 3)
	if err != nil || len(sent) != 1 {
		t.Fatal(err, sent)
	}
}
