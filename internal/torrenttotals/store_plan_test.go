package torrenttotals

import (
	"regexp"
	"strings"
	"testing"
	"time"
)

var downloadsSeqScan = regexp.MustCompile(`Seq Scan on downloads .*loops=(\d+)`)

// With a few huge packs the planner rightly prefers reading the whole downloads
// table, but once: a pass per torrent outlived the recorder's timeouts.
func TestBigPacksReadDownloadsOnce(t *testing.T) {
	s, db := newStore(t)
	const packs = 10
	exec(t, db, `INSERT INTO downloads (user_id, info_hash, file_index, file_path, file_size, name, magnet, status)
	 SELECT 0, repeat(to_hex(i % $1), 40), i, '', 1, 'n', 'm', 'completed' FROM generate_series(1, 20000) i`, packs)
	exec(t, db, `ANALYZE downloads`)
	// A parallel scan reports its workers as loops.
	db.SetMaxOpenConns(1)
	exec(t, db, `SET max_parallel_workers_per_gather = 0`)
	hashes, ones, nulls, now := make([]string, packs), make([]int64, packs), make([]*time.Time, packs), make([]time.Time, packs)
	for i := range hashes {
		hashes[i], ones[i], now[i] = strings.Repeat(string(rune('0'+i)), 40), 1, time.Now()
	}
	for name, c := range map[string]struct {
		q    string
		args []any
	}{
		"rows": {qRows, []any{hashes}},
		"add":  {qAdd, []any{hashes, ones, ones, ones, ones, nulls, nulls, now, now}},
	} {
		plan := explain(t, db, `ANALYZE `+c.q, c.args...)
		scans := downloadsSeqScan.FindAllStringSubmatch(plan, -1)
		if len(scans) != 1 || scans[0][1] != "1" {
			t.Errorf("%s must read downloads once, got %v\n%s", name, scans, plan)
		}
	}
	if m := totalsOf(t, s, hashes...); len(m) != packs {
		t.Errorf("%d of %d torrents counted", len(m), packs)
	}
}

// Rows of one torrent stored in both spellings are one torrent, and a hash
// without letters, whose spellings are the same, is not lost or doubled.
func TestBothSpellingsAreOneTorrent(t *testing.T) {
	s, db := newStore(t)
	digits := strings.Repeat("7", 40)
	addRow(t, db, strings.ToUpper(hashA), 0, "completed")
	exec(t, db, `UPDATE downloads SET created_at = now() - interval '1 hour'`)
	addRow(t, db, hashA, 1, "downloading")
	addRow(t, db, digits, 0, "completed")
	got, err := s.Rows(t.Context(), []string{hashA, digits, hashA})
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 2 || got[hashA].Finished || !got[digits].Finished {
		t.Errorf("rows = %+v", got)
	}
	if age := got[hashA].Age; age < time.Hour || age > 61*time.Minute {
		t.Errorf("the oldest row of either spelling counts, got %v", age)
	}
	add(t, s, Delta{InfoHash: hashA, Uploaded: 3}, Delta{InfoHash: digits, Uploaded: 5})
	if a, d := get(t, s, hashA).Uploaded, get(t, s, digits).Uploaded; a != 3 || d != 5 {
		t.Errorf("uploaded = %d and %d, want 3 and 5", a, d)
	}
}
