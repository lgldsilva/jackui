package seedgoal

import (
	"testing"
	"time"
)

func TestGoalSelectionInsertedDuringTick(t *testing.T) {
	for name, query := range map[string]string{
		"resume": `UPDATE publication_intents SET state='staged',failure=NULL,revision=revision+1 WHERE state='failed'`,
		"local":  `INSERT INTO downloads(user_id,info_hash,file_index,file_path,file_size,name,magnet) SELECT 1,info_hash,1,'',100,'more','' FROM downloads`,
		"drive": `INSERT INTO publication_intents(id,idempotency_key,owner_id,source_node_id,source_path,asset_id,asset_version,
 destination_id,target_account_id,content_size,content_digest_algorithm,content_digest,state,revision,display_name)
 SELECT 'id','key',1,'node','swarm/'||info_hash||'/1','asset',info_hash,'dest','account',100,'sha256',repeat('b',64),'staged',1,'file' FROM downloads`,
	} {
		t.Run(name, func(t *testing.T) {
			db := goalDB(t, 1)
			if name == "resume" {
				goalExec(t, db, `INSERT INTO publication_intents(id,idempotency_key,owner_id,source_node_id,source_path,asset_id,asset_version,
 destination_id,target_account_id,content_size,content_digest_algorithm,content_digest,state,revision,display_name,failure)
 SELECT 'id','key',1,'node','swarm/'||info_hash||'/1','asset',info_hash,'dest','account',100,'sha256',repeat('b',64),'failed',1,'file','cancelled' FROM downloads`)
			}
			now := time.Now()
			p := Proof{Handle: 1, Amigos: true, Valid: map[int]bool{0: true}, Current: func() bool { return true }}
			w := Watch{DB: db, Observe: func(map[string]bool) map[string]Proof { return map[string]Proof{reviewHash: p} }}
			if _, err := w.Tick(t.Context(), now); err != nil {
				t.Fatal(err)
			}
			p.Uploaded = 105
			inserted := false
			p.Current = func() bool {
				if !inserted {
					goalExec(t, db, query)
					inserted = true
				}
				return true
			}
			if _, err := w.Tick(t.Context(), now.Add(time.Minute)); err == nil || !inserted || len(w.previous) != 0 {
				t.Fatal("accepted stale interval", err)
			}
			assertNoCredit(t, db)
		})
	}
}

func TestGoalFirstProofBeforePause(t *testing.T) {
	db := goalDB(t, 1)
	goalExec(t, db, `UPDATE downloads SET completed_at=now()-interval '2 days'`)
	now := time.Now().Truncate(time.Second)
	w := Watch{DB: db, Observe: func(map[string]bool) map[string]Proof {
		return map[string]Proof{reviewHash: {Handle: 1, Amigos: true, Valid: map[int]bool{0: true}, Current: func() bool { return true }}}
	}}
	if _, err := w.Tick(t.Context(), now); err != nil {
		t.Fatal(err)
	}
	w = Watch{DB: db, Observe: func(map[string]bool) map[string]Proof { return map[string]Proof{reviewHash: {Paused: true}} }}
	at := now.Add(time.Minute)
	if ns, err := w.Tick(t.Context(), at); err != nil || len(ns) != 0 {
		t.Fatal(err, ns)
	}
	var ok bool
	if err := db.QueryRow(`SELECT stopped_since=$1 AND credited_until IS NULL FROM seed_goals`, at).Scan(&ok); err != nil || !ok {
		t.Fatal(err, ok)
	}
}

func TestGoalWholeWithoutLayout(t *testing.T) {
	db := goalDB(t, 1)
	goalExec(t, db, `UPDATE downloads SET file_index=-2,file_size=10`)
	now := time.Now()
	w := Watch{DB: db, Observe: func(map[string]bool) map[string]Proof {
		return map[string]Proof{reviewHash: {Lengths: map[int]int64{0: 5, 2: 4}, Total: 10}}
	}}
	if _, err := w.Tick(t.Context(), now); err != nil {
		t.Fatal(err)
	}
	goalExec(t, db, `UPDATE seed_goals SET seeded_seconds=273600`)
	w.Observe = nil
	if _, err := w.Tick(t.Context(), now.Add(time.Minute)); err != nil {
		t.Fatal(err)
	}
	var ok bool
	if err := db.QueryRow(`SELECT generation=1 AND selected='{0,2}' AND seeded_seconds=273600 AND selected_bytes=9 FROM seed_goals`).Scan(&ok); err != nil || !ok {
		t.Fatal(err, ok)
	}
}

func TestGoalOtherPrimaryBreaksContinuity(t *testing.T) {
	db := goalDB(t, 1)
	now := time.Now()
	p := Proof{Handle: 1, Amigos: true, Valid: map[int]bool{0: true}, Current: func() bool { return true }}
	a := Watch{DB: db, Observe: func(map[string]bool) map[string]Proof { return map[string]Proof{reviewHash: p} }}
	b := a
	tick := func(w *Watch, sec int, up int64) {
		t.Helper()
		p.Uploaded = up
		if _, err := w.Tick(t.Context(), now.Add(time.Duration(sec)*time.Second)); err != nil {
			t.Fatal(err)
		}
	}
	tick(&a, 0, 0)
	tick(&a, 60, 2)
	p.Paused = true
	tick(&b, 120, 3)
	p.Paused = false
	tick(&b, 150, 4) // the episode has cleared by the time A returns
	tick(&a, 179, 109)
	tick(&a, 239, 110)
	var ok bool
	if err := db.QueryRow(`SELECT seeded_seconds=120 AND uploaded_bytes=3 AND met_at IS NULL FROM seed_goals`).Scan(&ok); err != nil || !ok {
		t.Fatal("credited interrupted interval or lost earned credit", err)
	}
}
