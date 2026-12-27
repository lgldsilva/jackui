package torrenttotals

import (
	"context"
	"database/sql"
	"errors"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/lgldsilva/jackui/internal/dbtest"
)

var hashA, hashB = strings.Repeat("a", 40), strings.Repeat("b", 40)

func newStore(t *testing.T) (*Store, *sql.DB) {
	t.Helper()
	db := dbtest.NewDB(t)
	s, err := New(db)
	if err != nil {
		t.Fatal(err)
	}
	return s, db
}

func exec(t *testing.T, db *sql.DB, q string, args ...any) {
	t.Helper()
	if _, err := db.ExecContext(t.Context(), q, args...); err != nil {
		t.Fatal(err)
	}
}

func addRow(t *testing.T, db *sql.DB, hash string, file int, status string) {
	t.Helper()
	exec(t, db, `INSERT INTO downloads (user_id, info_hash, file_index, file_path, file_size, name, magnet, status)
	 VALUES (0, $1, $2, '', 1, 'n', 'm', $3)`, hash, file, status)
}

// add writes the deltas as measured since now, under the rows there are now,
// unless they say otherwise.
func add(t *testing.T, s *Store, d ...Delta) {
	t.Helper()
	for i := range d {
		if d[i].Since.IsZero() {
			d[i].Since = time.Now()
		}
		if d[i].RowSince.IsZero() {
			d[i].RowSince = time.Now().Add(time.Minute)
		}
	}
	if err := s.Add(t.Context(), d); err != nil {
		t.Fatal(err)
	}
}

func get(t *testing.T, s *Store, hash string) Totals {
	t.Helper()
	tot, ok := totalsOf(t, s, hash)[hash]
	if !ok {
		t.Fatalf("no totals for %s", hash)
	}
	return tot
}

// totalsOf returns the written totals of the anonymous user's torrents.
func totalsOf(t *testing.T, s *Store, hashes ...string) map[string]Totals {
	t.Helper()
	asked := make([]Asked, len(hashes))
	for i, h := range hashes {
		asked[i].InfoHash = h
	}
	stored, err := s.Get(t.Context(), asked)
	if err != nil {
		t.Fatal(err)
	}
	out := map[string]Totals{}
	for a, st := range stored {
		if st.Written {
			out[a.InfoHash] = st.Totals
		}
	}
	return out
}

func TestAddAccumulatesDeltas(t *testing.T) {
	s, db := newStore(t)
	addRow(t, db, hashA, 0, "downloading")
	early, late := time.Now().Add(-time.Hour).Truncate(time.Second), time.Now().Add(-time.Minute).Truncate(time.Second)
	exec(t, db, `UPDATE downloads SET created_at = now() - interval '1 hour'`)
	began := time.Now().Add(-10 * time.Minute).Truncate(time.Second)
	add(t, s, Delta{InfoHash: hashA, Downloaded: 10, Uploaded: 1, ActiveSeconds: 60, LastActivityAt: late, Since: began})
	first := get(t, s, hashA)
	if first.SeenCompleteAt != nil {
		t.Errorf("never seen complete must stay unknown, got %v", first.SeenCompleteAt)
	}
	if !first.CountedSince.Equal(began) {
		t.Errorf("counted since %v, want %v", first.CountedSince, began)
	}
	// An older observation (another node's) must not move the times back, and
	// one from a clock ahead must not land in the future.
	add(t, s, Delta{InfoHash: hashA, Downloaded: 5, Uploaded: 2, LastActivityAt: early, SeenCompleteAt: time.Now().Add(time.Hour)})
	got := get(t, s, hashA)
	if got.Downloaded != 15 || got.Uploaded != 3 {
		t.Errorf("deltas must add up, got %+v", got)
	}
	if !got.LastActivityAt.Equal(late) {
		t.Errorf("last activity = %v, want %v", got.LastActivityAt, late)
	}
	if got.SeenCompleteAt == nil || time.Until(*got.SeenCompleteAt) > time.Minute {
		t.Errorf("seen complete = %v, want about now", got.SeenCompleteAt)
	}
	if !got.CountedSince.Equal(first.CountedSince) {
		t.Error("a later write must not move counted_since")
	}
}

// Two nodes running the same torrent at once: the bytes of both count, the
// wall-clock time only once.
func TestAddFromTwoNodes(t *testing.T) {
	s, db := newStore(t)
	addRow(t, db, hashA, 0, "completed")
	d := Delta{InfoHash: hashA, Uploaded: 100, ActiveSeconds: 300, SeedingSeconds: 300}
	add(t, s, d)
	add(t, s, d) // the other node, the same 5 minutes
	got := get(t, s, hashA)
	if got.Uploaded != 200 {
		t.Errorf("uploaded = %d, want 200", got.Uploaded)
	}
	if got.ActiveSeconds > 305 || got.SeedingSeconds > 305 {
		t.Errorf("overlapping time counted twice: %+v", got)
	}
	pass(t, db, 300)
	add(t, s, d)
	if again := get(t, s, hashA); again.ActiveSeconds < got.ActiveSeconds+300 {
		t.Errorf("time that did pass must count in full, got %d", again.ActiveSeconds)
	}
}

// pass moves the totals into the past.
func pass(t *testing.T, db *sql.DB, seconds int) {
	t.Helper()
	exec(t, db, `UPDATE torrent_totals SET active_at = active_at - make_interval(secs => $1),
	 seeding_at = seeding_at - make_interval(secs => $1)`, seconds)
}

// A paused copy on another node moves bytes now and then, but no time: it must
// not use up the time of the node that runs. Nor may one kind use up the other.
func TestAddKeepsTimeReferencesApart(t *testing.T) {
	s, db := newStore(t)
	addRow(t, db, hashA, 0, "completed")
	add(t, s, Delta{InfoHash: hashA, ActiveSeconds: 300, SeedingSeconds: 300})
	for range 10 {
		pass(t, db, 150)
		add(t, s, Delta{InfoHash: hashA, Uploaded: 1})
		pass(t, db, 150)
		add(t, s, Delta{InfoHash: hashA, ActiveSeconds: 300})
	}
	add(t, s, Delta{InfoHash: hashA, SeedingSeconds: 3000})
	if got := get(t, s, hashA); got.ActiveSeconds != 3300 || got.SeedingSeconds != 3300 {
		t.Errorf("active/seeding = %d/%d, want 3300/3300", got.ActiveSeconds, got.SeedingSeconds)
	}
}

func TestAddConcurrentWritersLoseNothing(t *testing.T) {
	s, db := newStore(t)
	addRow(t, db, hashA, 0, "downloading")
	addRow(t, db, hashB, 0, "downloading")
	const writers, rounds = 4, 10
	var wg sync.WaitGroup
	errs := make(chan error, writers*rounds)
	for w := range writers {
		wg.Go(func() {
			now := time.Now()
			batch := []Delta{{InfoHash: hashA, Downloaded: 1, Since: now, RowSince: now}, {InfoHash: hashB, Downloaded: 1, Since: now, RowSince: now}}
			if w%2 == 1 {
				batch[0], batch[1] = batch[1], batch[0]
			}
			for range rounds {
				errs <- s.Add(context.Background(), batch)
			}
		})
	}
	wg.Wait()
	close(errs)
	for err := range errs {
		if err != nil {
			t.Fatal(err)
		}
	}
	for _, h := range []string{hashA, hashB} {
		if got := get(t, s, h).Downloaded; got != writers*rounds {
			t.Errorf("%s downloaded = %d, want %d", h[:4], got, writers*rounds)
		}
	}
}

// A torrent that was only streamed or probed leaves no trace.
func TestAddSkipsTorrentsWithoutDownload(t *testing.T) {
	s, db := newStore(t)
	addRow(t, db, hashA, 0, "queued")
	add(t, s, Delta{InfoHash: hashA, Downloaded: 1}, Delta{InfoHash: hashB, Downloaded: 1})
	m := totalsOf(t, s, hashA, hashB)
	if _, ok := m[hashB]; ok || len(m) != 1 {
		t.Errorf("only the download's torrent may be stored, got %v", m)
	}
}

// Totals never begin before the oldest download row there is.
func TestAddClampsCountedSince(t *testing.T) {
	s, db := newStore(t)
	addRow(t, db, hashA, 0, "queued")
	add(t, s, Delta{InfoHash: hashA, Downloaded: 1, Since: time.Now().Add(-time.Hour)})
	row := rowOf(t, s, hashA)
	if got := get(t, s, hashA).CountedSince; !got.Equal(row.Since) {
		t.Errorf("counted since %v, want the row's %v", got, row.Since)
	}
}

func rowOf(t *testing.T, s *Store, hash string) Row {
	t.Helper()
	m, err := s.Rows(t.Context(), []string{hash})
	if err != nil {
		t.Fatal(err)
	}
	return m[hash]
}

// Every row of the torrent deleted and one added again at once: the old totals
// are void, and so is what was measured under the deleted rows.
func TestTotalsDoNotOutliveTheDownloads(t *testing.T) {
	s, db := newStore(t)
	addRow(t, db, hashA, 0, "completed")
	old := rowOf(t, s, hashA)
	add(t, s, Delta{InfoHash: hashA, Uploaded: 7, RowSince: old.Since})
	exec(t, db, `DELETE FROM downloads`)
	addRow(t, db, hashA, 0, "completed")
	absent := func(when string) {
		t.Helper()
		if m := totalsOf(t, s, hashA); len(m) != 0 {
			t.Errorf("%s: totals = %+v; want none", when, m)
		}
	}
	absent("added again")
	add(t, s, Delta{InfoHash: hashA, Uploaded: 5, RowSince: old.Since})
	absent("late write of the old measurement")
	add(t, s, Delta{InfoHash: hashA, Uploaded: 2, RowSince: rowOf(t, s, hashA).Since})
	if got := get(t, s, hashA).Uploaded; got != 2 {
		t.Errorf("uploaded = %d, want 2", got)
	}
}

func TestAddPurgesLeftovers(t *testing.T) {
	s, db := newStore(t)
	addRow(t, db, hashA, 0, "completed")
	addRow(t, db, strings.ToUpper(hashB), 0, "completed")
	add(t, s, Delta{InfoHash: hashA, Uploaded: 7}, Delta{InfoHash: hashB, Uploaded: 7})
	exec(t, db, `DELETE FROM downloads WHERE info_hash = $1`, hashA)
	add(t, s)
	var left string
	if err := db.QueryRowContext(t.Context(), `SELECT string_agg(info_hash, ',') FROM torrent_totals`).Scan(&left); err != nil || left != hashB {
		t.Errorf("left = %q, %v; want only the torrent still downloaded", left, err)
	}
}

func TestRows(t *testing.T) {
	s, db := newStore(t)
	upper, archived := strings.Repeat("c", 40), strings.Repeat("d", 40)
	addRow(t, db, hashA, 0, "completed")
	addRow(t, db, hashA, 1, "completed")
	addRow(t, db, hashA, 2, "paused")
	exec(t, db, `UPDATE downloads SET archived_at = now() WHERE file_index = 2`)
	exec(t, db, `UPDATE downloads SET created_at = now() - interval '1 hour' WHERE file_index = 1`)
	addRow(t, db, hashB, 0, "completed")
	addRow(t, db, hashB, 1, "downloading")
	addRow(t, db, strings.ToUpper(upper), 0, "completed")
	addRow(t, db, archived, 0, "completed")
	exec(t, db, `UPDATE downloads SET archived_at = now() WHERE info_hash = $1`, archived)
	none := strings.Repeat("e", 40)
	got, err := s.Rows(t.Context(), []string{hashA, hashB, upper, archived, none})
	if err != nil {
		t.Fatal(err)
	}
	if got[hashA].SelectedBytes != 2 || got[hashB].SelectedBytes != 0 || got[upper].SelectedBytes != 1 || got[archived].SelectedBytes != 0 {
		t.Errorf("selected bytes must exclude archived rows and unfinished selections: %+v", got)
	}
	if !got[hashA].Finished || got[hashB].Finished || !got[upper].Finished || got[archived].Finished {
		t.Errorf("finished wrong: %+v", got)
	}
	if _, ok := got[none]; ok || len(got) != 4 {
		t.Errorf("rows = %+v, want those of the 4 downloaded torrents", got)
	}
	if age := got[hashA].Age; age < time.Hour || age > 61*time.Minute || time.Since(got[hashA].Since) < time.Hour {
		t.Errorf("the oldest row counts, got %+v", got[hashA])
	}
}

// Rows from before hashes were stored in lower case count, and finding them
// does not read the whole downloads table.
func TestUpperCaseRowsUseTheIndex(t *testing.T) {
	s, db := newStore(t)
	exec(t, db, `INSERT INTO downloads (user_id, info_hash, file_index, file_path, file_size, name, magnet, status)
	 SELECT 0, CASE WHEN i % 2 = 0 THEN h ELSE upper(h) END, 0, '', 1, 'n', 'm', 'completed'
	 FROM (SELECT i, md5(i::text) || left(md5(i::text), 8) AS h FROM generate_series(1, 20000) i) x`)
	exec(t, db, `ANALYZE downloads`)
	var hashes []string
	if err := db.QueryRowContext(t.Context(), `SELECT string_agg(DISTINCT lower(info_hash), ',') FROM
	 (SELECT info_hash FROM downloads ORDER BY id LIMIT 200) x`).Scan(scanList{&hashes}); err != nil {
		t.Fatal(err)
	}
	deltas := make([]Delta, len(hashes))
	for i, h := range hashes {
		deltas[i] = Delta{InfoHash: h, Uploaded: 1}
	}
	add(t, s, deltas...)
	if m := totalsOf(t, s, hashes...); len(m) != 200 {
		t.Fatalf("%d of 200 torrents counted", len(m))
	}
	exec(t, db, `ANALYZE torrent_totals`)
	now := make([]time.Time, len(hashes))
	ones, nulls := make([]int64, len(hashes)), make([]*time.Time, len(hashes))
	for name, q := range map[string][]any{
		qRows:  {hashes},
		qPurge: nil,
		qGet:   {ones, hashes},
		qAdd:   {hashes, ones, ones, ones, ones, nulls, nulls, now, now},
	} {
		plan := explain(t, db, name, q...)
		if strings.Contains(plan, "Seq Scan on downloads") || !strings.Contains(plan, "idx_dl_hash_file") {
			t.Errorf("plan of %s\n%s", name, plan)
		}
	}
}

// scanList reads a comma-separated text.
type scanList struct{ to *[]string }

func (l scanList) Scan(v any) error {
	*l.to = strings.Split(v.(string), ",")
	return nil
}

func explain(t *testing.T, db *sql.DB, q string, args ...any) string {
	t.Helper()
	rows, err := db.QueryContext(t.Context(), `EXPLAIN `+q, args...)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	var plan strings.Builder
	for rows.Next() {
		var line string
		if err := rows.Scan(&line); err != nil {
			t.Fatal(err)
		}
		plan.WriteString(line + "\n")
	}
	if err := rows.Err(); err != nil {
		t.Fatal(err)
	}
	return plan.String()
}

func TestStoreInvalidAndClosed(t *testing.T) {
	if _, err := New(nil); !errors.Is(err, ErrInvalid) {
		t.Errorf("New(nil) = %v", err)
	}
	var none *Store
	if err := none.Add(t.Context(), nil); !errors.Is(err, ErrInvalid) {
		t.Errorf("nil Add = %v", err)
	}
	if _, err := none.Get(t.Context(), nil); !errors.Is(err, ErrInvalid) {
		t.Errorf("nil Get = %v", err)
	}
	if _, err := none.Rows(t.Context(), nil); !errors.Is(err, ErrInvalid) {
		t.Errorf("nil Rows = %v", err)
	}
	s, db := newStore(t)
	_ = db.Close()
	if m, err := s.Get(t.Context(), nil); err != nil || len(m) != 0 {
		t.Errorf("nothing asked, nothing queried: %v %v", m, err)
	}
	if err := s.Add(t.Context(), []Delta{{InfoHash: hashA}}); err == nil {
		t.Error("Add on a closed pool must fail")
	}
	if _, err := s.Get(t.Context(), []Asked{{InfoHash: hashA}}); err == nil {
		t.Error("Get on a closed pool must fail")
	}
	if _, err := s.Rows(t.Context(), []string{hashA}); err == nil {
		t.Error("Rows on a closed pool must fail")
	}
}
