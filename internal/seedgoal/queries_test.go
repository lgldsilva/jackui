package seedgoal

import (
	"testing"
	"time"
)

func TestGoalPackPlan(t *testing.T) {
	if testing.Short() {
		t.Skip("pack query plans")
	}
	db := goalDB(t, 0)
	for _, q := range []string{
		`INSERT INTO downloads(user_id,info_hash,file_index,file_path,file_size,name,magnet,status,completed_at)
 SELECT 1,repeat('a',40),i,'pack/'||i,100,'pack','magnet:?tr=https://amigos-share.club','completed',now() FROM generate_series(0,13999) i`,
		`INSERT INTO publication_intents(id,idempotency_key,owner_id,source_node_id,source_path,asset_id,asset_version,
 destination_id,target_account_id,content_size,content_digest_algorithm,content_digest,state,revision,display_name)
 SELECT 'id-'||i,'key-'||i,1,'node','swarm/'||repeat('a',40)||'/'||i,'asset-'||i,repeat('a',40),
 'dest','account',100,'sha256',repeat('b',64),'staged',1,'file' FROM generate_series(0,13999) i`,
		"ANALYZE downloads", "ANALYZE publication_intents"} {
		if _, err := db.Exec(q); err != nil {
			t.Fatal(err)
		}
	}
	w := Watch{DB: db}
	for range 2 {
		start := time.Now()
		if _, err := w.Tick(t.Context(), start); err != nil {
			t.Fatal(err)
		}
		t.Log("tick", time.Since(start))
	}
	var ok bool
	if err := db.QueryRow("SELECT cardinality(selected)=14000 AND octet_length(progress)=168001 AND selected_bytes=1400000 FROM seed_goals").Scan(&ok); err != nil || !ok {
		t.Fatal(err)
	}
	for _, q := range []string{localSQL, driveSQL, ledgerSQL + " FOR UPDATE"} {
		rows, err := db.Query("EXPLAIN (ANALYZE, BUFFERS) "+q, 0, nil)
		if err != nil {
			t.Fatal(err)
		}
		for rows.Next() {
			var s string
			if err := rows.Scan(&s); err != nil {
				t.Fatal(err)
			}
			t.Log(s)
		}
		if err := rows.Err(); err != nil {
			t.Fatal(err)
		}
	}
}

func BenchmarkGoalPack(b *testing.B) {
	rows := make([]Source, 14000)
	for i := range rows {
		rows[i] = Source{Index: i, Size: 100, Done: true}
	}
	g := goal{Progress: progress{}}
	for b.Loop() {
		fold(&g, rows, Proof{}, time.Now())
	}
}
