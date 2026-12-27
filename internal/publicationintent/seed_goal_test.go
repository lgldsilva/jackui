package publicationintent

import (
	"testing"
	"time"

	"github.com/lgldsilva/jackui/internal/dbtest"
	"github.com/lgldsilva/jackui/internal/seedgoal"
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
		if err := db.QueryRow("SELECT generation=2 AND seeded_seconds=0 AND met_at IS NULL AND eligible=2 AND ARRAY(SELECT file_index FROM seed_goal_indices ORDER BY file_index)='{0,2}' AND reason='seed_not_requested' FROM seed_goals").Scan(&ok); err != nil || !ok {
			t.Fatal(err, ok)
		}
	}
	check()
	if _, err := s.StopSeed(t.Context(), 7, verified.ID); err != nil {
		t.Fatal(err)
	}
	check()
}

func TestGoalPackCancel(t *testing.T) {
	s := newPackStore(t)
	dbtest.SeedUsers(t, s.db, 7)
	ctx := t.Context()
	k := PackKey{packHash, "a", "l"}
	if _, err := s.db.Exec("INSERT INTO publication_tracker_domains VALUES(7,$1,'amigos-share.club')", packHash); err != nil {
		t.Fatal(err)
	}
	samples := map[string]int64{}
	for i := range 2 {
		in := packIntent(7, packHash, i, "a", "l")
		if _, err := s.Create(ctx, in); err != nil {
			t.Fatal(err)
		}
		samples[in.ID] = in.ContentSize
	}
	read := func(id string) (int64, bool) { n, ok := samples[id]; return n, ok }
	cancel := func() (int64, error) { return s.CancelPackSample(ctx, 7, k, read) }
	if _, err := s.db.Exec(`ALTER TABLE seed_goals ADD CONSTRAINT reject_cancel CHECK(false) NOT VALID`); err != nil {
		t.Fatal(err)
	}
	if _, err := cancel(); err == nil {
		t.Fatal("cancel committed without ledger")
	}
	if _, err := s.db.Exec(`ALTER TABLE seed_goals DROP CONSTRAINT reject_cancel`); err != nil {
		t.Fatal(err)
	}
	if n, err := cancel(); err != nil || n != 2 {
		t.Fatal(err, n)
	}
	var ok bool
	if err := s.db.QueryRow(`SELECT eligible=1 AND removed_at IS NOT NULL AND octet_length(progress)=25 FROM seed_goals`).Scan(&ok); err != nil || !ok {
		t.Fatal(err, ok)
	}
}

func TestGoalVerificationIncremental(t *testing.T) {
	db := dbtest.NewIsolatedDB(t)
	dbtest.SeedUsers(t, db, 7)
	if _, err := db.Exec(`INSERT INTO publication_tracker_domains VALUES(7,$1,'amigos-share.club')`, seedTestHash); err != nil {
		t.Fatal(err)
	}
	verify := func(id, idx string) {
		t.Helper()
		in := torrentFixture(id)
		in.SourcePath = "swarm/" + seedTestHash + "/" + idx
		in.DestinationID = "dest-" + id
		in.Origin.FileIndex = int(idx[0] - '0')
		verifyFixture(t, db, in)
	}
	verify("first", "2")
	if _, err := db.Exec(`UPDATE seed_goals SET seeded_seconds=273600,met_at=now()`); err != nil {
		t.Fatal(err)
	}
	verify("second", "3")
	var ok bool
	if err := db.QueryRow(`SELECT generation=2 AND seeded_seconds=0 AND met_at IS NULL AND octet_length(progress)<=13 FROM seed_goals`).Scan(&ok); err != nil || !ok {
		t.Errorf("verification rebuilt packed progress or missed atomic reset: %v", err)
	}
	if _, err := db.Exec(`UPDATE seed_goals SET seeded_seconds=42`); err != nil {
		t.Fatal(err)
	}
	verify("duplicate", "3")
	w := seedgoal.Watch{DB: db}
	views, err := w.List(t.Context(), 7, nil)
	if err != nil || len(views) != 1 || views[0].Generation != 2 || views[0].RemainingSeconds != 273600-42 {
		t.Fatal(views, err)
	}
	if _, err := w.Tick(t.Context(), time.Now()); err != nil {
		t.Fatal(err)
	}
	if err := db.QueryRow(`SELECT generation=2 AND seeded_seconds=42 AND selected='{2,3}' AND octet_length(progress)=25 FROM seed_goals`).Scan(&ok); err != nil || !ok {
		t.Fatal("bulk fold lost indices or reset twice", err)
	}
}
