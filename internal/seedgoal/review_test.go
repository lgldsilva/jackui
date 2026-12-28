package seedgoal

import (
	"database/sql"
	"testing"
	"time"
)

const reviewHash = "0000000000000000000000000000000000000001"

func goalExec(t *testing.T, db *sql.DB, query string) {
	t.Helper()
	if _, err := db.Exec(query); err != nil {
		t.Fatal(err)
	}
}

func TestGoalExpiredReattach(t *testing.T) {
	for _, path := range []string{"list", "tick", "record"} {
		t.Run(path, func(t *testing.T) {
			db := goalDB(t, 1)
			w := Watch{DB: db}
			ctx := t.Context()
			if _, err := w.Tick(ctx, time.Now()); err != nil {
				t.Fatal(err)
			}
			goalExec(t, db, `UPDATE seed_goals SET seeded_seconds=273600,removed_at=now()-interval '15 days'`)
			switch path {
			case "list":
				v, err := w.List(ctx, 1, nil)
				if err != nil || len(v) != 1 || v[0].RemainingSeconds != target {
					t.Fatal(err, v)
				}
				return
			case "tick":
				if _, err := w.Tick(ctx, time.Now()); err != nil {
					t.Fatal(err)
				}
			case "record":
				tx, err := db.Begin()
				if err != nil {
					t.Fatal(err)
				}
				defer tx.Rollback()
				if err := Record(ctx, tx, []Source{{Key: Key{1, reviewHash}}}, nil); err != nil {
					t.Fatal(err)
				}
				if err := tx.Commit(); err != nil {
					t.Fatal(err)
				}
			}
			assertNoCredit(t, db)
		})
	}
}

func assertNoCredit(t *testing.T, db *sql.DB) {
	t.Helper()
	var ok bool
	if err := db.QueryRow(`SELECT seeded_seconds=0 AND uploaded_bytes=0 FROM seed_goals`).Scan(&ok); err != nil || !ok {
		t.Fatal("stale credit", err)
	}
}

func TestGoalInvalidTick(t *testing.T) {
	for _, path := range []string{"archive", "stop", "rollback"} {
		t.Run(path, func(t *testing.T) {
			db := goalDB(t, 1)
			ctx := t.Context()
			now := time.Now()
			p := Proof{Handle: 1, Amigos: true, Valid: map[int]bool{0: true}, Current: func() bool { return true }}
			w := Watch{DB: db, Observe: func(map[string]bool) map[string]Proof { return map[string]Proof{reviewHash: p} }}
			if _, err := w.Tick(ctx, now); err != nil {
				t.Fatal(err)
			}
			p.Uploaded = 100
			if path == "rollback" {
				goalExec(t, db, `ALTER TABLE seed_goals ADD CONSTRAINT reject_tick CHECK(false) NOT VALID`)
				p.Paused = true
				if _, err := w.Tick(ctx, now.Add(time.Minute)); err == nil {
					t.Fatal("expected rollback")
				}
				goalExec(t, db, `ALTER TABLE seed_goals DROP CONSTRAINT reject_tick`)
				p.Paused = false
				if _, err := w.Tick(ctx, now.Add(119*time.Second)); err != nil {
					t.Fatal(err)
				}
			} else {
				query := `UPDATE downloads SET archived_at=now()`
				if path == "stop" {
					query = `UPDATE downloads SET seed_stopped_at=now()`
				}
				changed := false
				p.Current = func() bool {
					if !changed {
						goalExec(t, db, query)
						changed = true
					}
					return true
				}
				if _, err := w.Tick(ctx, now.Add(time.Minute)); err == nil {
					t.Fatal("accepted concurrent source mutation")
				}
				if !changed {
					t.Fatal("selection did not race")
				}
			}
			assertNoCredit(t, db)
		})
	}
}

func TestGoalDetachedPrivate(t *testing.T) {
	db := goalDB(t, 1)
	ctx := t.Context()
	now := time.Now()
	w := Watch{DB: db, Started: now}
	if _, err := w.Tick(ctx, now); err != nil {
		t.Fatal(err)
	}
	goalExec(t, db, `UPDATE downloads SET user_id=2,keep_seeding=true,file_path='/private/u2/test'`)
	w.Observe = func(map[string]bool) map[string]Proof {
		return map[string]Proof{reviewHash: {Paused: true, Amigos: true}}
	}
	v, err := w.List(ctx, 1, nil)
	if err != nil || len(v) != 1 || v[0].Reason != "unknown" {
		t.Errorf("private proof: %v %v", v, err)
	}
	ns, err := w.Tick(ctx, now.Add(time.Hour))
	if err != nil || len(ns) != 1 || ns[0].Body != "unknown: 1 — /downloads" {
		t.Fatal(err, ns)
	}
}

func TestGoalEmptyPolling(t *testing.T) {
	w := Watch{DB: goalDB(t, 1), Observe: func(map[string]bool) map[string]Proof { t.Fatal("unexpected engine scan"); return nil }}
	if _, err := w.List(t.Context(), 2, nil); err != nil {
		t.Fatal(err)
	}
}

func TestGoalScopedPolling(t *testing.T) {
	db := goalDB(t, 2)
	goalExec(t, db, `UPDATE downloads SET user_id=2 WHERE right(info_hash,1)='2'`)
	seen := 0
	w := Watch{DB: db, Observe: func(wanted map[string]bool) map[string]Proof {
		seen++
		if len(wanted) != 1 || !wanted[reviewHash] {
			t.Fatal(wanted)
		}
		return nil
	}}
	if _, err := w.List(t.Context(), 1, nil); err != nil || seen != 1 {
		t.Fatal(err, seen)
	}
}

func TestGoalConcurrentPrimaries(t *testing.T) {
	db := goalDB(t, 1)
	ctx := t.Context()
	now := time.Now().Truncate(time.Second)
	observe := func(map[string]bool) map[string]Proof {
		return map[string]Proof{reviewHash: {Handle: 1, Amigos: true, Valid: map[int]bool{0: true}, Current: func() bool { return true }}}
	}
	a, b := Watch{DB: db, Observe: observe}, Watch{DB: db, Observe: observe}
	for _, w := range []*Watch{&a, &b} {
		if _, err := w.Tick(ctx, now); err != nil {
			t.Fatal(err)
		}
	}
	start := make(chan struct{})
	result := make(chan error, 2)
	for _, w := range []*Watch{&a, &b} {
		go func() { <-start; _, err := w.Tick(ctx, now.Add(time.Minute)); result <- err }()
	}
	close(start)
	first, second := <-result, <-result
	if first != nil && second != nil {
		t.Fatal(first, second)
	}
	var seconds int64
	if err := db.QueryRow(`SELECT seeded_seconds FROM seed_goals`).Scan(&seconds); err != nil || seconds != 60 {
		t.Fatal(err, seconds)
	}
}
