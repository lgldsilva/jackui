package seedgoal

import (
	"database/sql"
	"testing"
	"time"

	"github.com/lgldsilva/jackui/internal/dbtest"
)

func goalDB(t *testing.T, n int) *sql.DB {
	t.Helper()
	db := dbtest.NewDB(t)
	dbtest.SeedUsers(t, db, 1, 2)
	_, err := db.Exec(`INSERT INTO downloads(user_id,info_hash,file_index,file_path,file_size,name,magnet,status,completed_at)
 SELECT 1,lpad(to_hex(i),40,'0'),0,'',100,'pack','magnet:?tr=https://amigos-share.club','completed',now()-interval '4 hours' FROM generate_series(1,$1::int) i`, n)
	if err != nil {
		t.Fatal(err)
	}
	return db
}

func TestGoalWatch(t *testing.T) {
	db := goalDB(t, 300)
	ctx := t.Context()
	now := time.Now().Truncate(time.Second).Add(999 * time.Nanosecond)
	w := Watch{DB: db, Started: now}
	check := func(at time.Time, level, feed int) {
		t.Helper()
		if _, err := w.Tick(ctx, at); err != nil {
			t.Fatal(err)
		}
		var ok bool
		err := db.QueryRow("SELECT count(*)=300 AND bool_and(warned=$1) AND (SELECT count(*) FROM notifications)=$2 FROM seed_goals", level, feed).Scan(&ok)
		if err != nil || !ok {
			t.Fatal(err, level, feed)
		}
	}
	check(now, 0, 0)
	check(now.Add(16*time.Minute), 1, 1)
	check(now.Add(17*time.Minute), 1, 1)
	w = Watch{DB: db, Started: now}
	check(now.Add(16*time.Hour), 2, 2)
	if _, err := db.Exec("DELETE FROM downloads"); err != nil {
		t.Fatal(err)
	}
	check(now.Add(17*time.Hour), 2, 2)
	if _, err := w.Tick(ctx, now.Add(16*24*time.Hour)); err != nil {
		t.Fatal(err)
	}
	var n int
	if err := db.QueryRow("SELECT count(*) FROM seed_goals").Scan(&n); err != nil || n != 0 {
		t.Fatal(err, n)
	}
}

func TestGoalReadAndOverlap(t *testing.T) {
	db := goalDB(t, 1)
	ctx := t.Context()
	now := time.Now().Truncate(time.Second).Add(999 * time.Nanosecond)
	var up int64
	w := Watch{DB: db, Observe: func(map[string]bool) map[string]Proof {
		return map[string]Proof{"0000000000000000000000000000000000000001": {Handle: 1, Uploaded: up, Amigos: true, Valid: map[int]bool{0: true}, Lengths: map[int]int64{0: 100}, Current: func() bool { return true }}}
	}}
	other := w
	tick := func(x *Watch, s int, n int64) {
		t.Helper()
		up = n
		if _, err := x.Tick(ctx, now.Add(time.Duration(s)*time.Second)); err != nil {
			t.Fatal(err)
		}
	}
	tick(&w, 0, 0)
	tick(&other, 30, 0)
	tick(&w, 60, 104)
	tick(&other, 90, 105)
	check := func(owner int64, state string) {
		t.Helper()
		v, err := w.List(ctx, owner, nil)
		if err != nil {
			t.Fatal(err)
		}
		if state == "" && len(v) == 0 {
			return
		}
		if len(v) != 1 || v[0].State != state {
			t.Fatal(v, state)
		}
	}
	check(1, "seeding")
	check(2, "")
	tick(&w, 120, 105)
	check(1, "fulfilled")
	if _, err := db.Exec(`INSERT INTO downloads(user_id,info_hash,file_index,file_path,file_size,name,magnet) SELECT 1,info_hash,1,'',100,'more','' FROM downloads`); err != nil {
		t.Fatal(err)
	}
	check(1, "downloading")
	var ok bool
	if err := db.QueryRow("SELECT cardinality(pending)=0 AND seeded_seconds=120 FROM seed_goals").Scan(&ok); err != nil || !ok {
		t.Fatal(err)
	}
}

func TestGoalFeedRollback(t *testing.T) {
	db := goalDB(t, 1)
	if _, err := db.Exec("ALTER TABLE notifications ADD CONSTRAINT goal_test CHECK(false) NOT VALID"); err != nil {
		t.Fatal(err)
	}
	w := Watch{DB: db}
	if _, err := w.Tick(t.Context(), time.Now()); err == nil {
		t.Fatal("no error")
	}
	if _, err := db.Exec("ALTER TABLE notifications DROP CONSTRAINT goal_test"); err != nil {
		t.Fatal(err)
	}
	var n int
	if err := db.QueryRow("SELECT count(*) FROM seed_goals").Scan(&n); err != nil || n != 0 {
		t.Fatal(err, n)
	}
	notices, err := w.Tick(t.Context(), time.Now())
	if err != nil || len(notices) != 1 {
		t.Fatal(err, notices)
	}
}

func TestGoalRevalidateBeforeCommit(t *testing.T) {
	db := goalDB(t, 1)
	now := time.Now().Truncate(time.Second).Add(999 * time.Nanosecond)
	calls := 0
	w := Watch{DB: db, Observe: func(map[string]bool) map[string]Proof {
		return map[string]Proof{"0000000000000000000000000000000000000001": {Handle: 1, Amigos: true, Valid: map[int]bool{0: true}, Lengths: map[int]int64{0: 100}, Current: func() bool { calls++; return calls == 1 }}}
	}}
	if _, err := w.Tick(t.Context(), now); err == nil || len(w.previous) > 0 {
		t.Fatal("accepted replaced handle")
	}
}
