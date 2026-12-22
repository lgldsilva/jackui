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

func add(t *testing.T, s *Store, d ...Delta) {
	t.Helper()
	if err := s.Add(t.Context(), d); err != nil {
		t.Fatal(err)
	}
}

func get(t *testing.T, s *Store, hash string) Totals {
	t.Helper()
	m, err := s.Get(t.Context(), []string{hash})
	if err != nil {
		t.Fatal(err)
	}
	tot, ok := m[hash]
	if !ok {
		t.Fatalf("no totals for %s", hash)
	}
	return tot
}

func TestAddAccumulatesDeltas(t *testing.T) {
	s, db := newStore(t)
	addRow(t, db, hashA, 0, "downloading")
	early, late := time.Now().Add(-time.Hour).Truncate(time.Second), time.Now().Add(-time.Minute).Truncate(time.Second)
	add(t, s, Delta{InfoHash: hashA, Downloaded: 10, Uploaded: 1, ActiveSeconds: 60, LastActivityAt: late})
	first := get(t, s, hashA)
	if first.SeenCompleteAt != nil {
		t.Errorf("never seen complete must stay unknown, got %v", first.SeenCompleteAt)
	}
	if since := time.Since(first.CountedSince); since < 59*time.Second || since > 2*time.Minute {
		t.Errorf("counting began with the measured time, got %s ago", since)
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
	exec(t, db, `UPDATE torrent_totals SET updated_at = now() - interval '300 seconds'`)
	add(t, s, d)
	if again := get(t, s, hashA); again.ActiveSeconds < got.ActiveSeconds+300 {
		t.Errorf("time that did pass must count in full, got %d", again.ActiveSeconds)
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
			batch := []Delta{{InfoHash: hashA, Downloaded: 1}, {InfoHash: hashB, Downloaded: 1}}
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
	m, err := s.Get(t.Context(), []string{hashA, hashB})
	if err != nil {
		t.Fatal(err)
	}
	if _, ok := m[hashB]; ok || len(m) != 1 {
		t.Errorf("only the download's torrent may be stored, got %v", m)
	}
}

func TestFinished(t *testing.T) {
	s, db := newStore(t)
	addRow(t, db, hashA, 0, "completed")
	addRow(t, db, hashA, 1, "completed")
	addRow(t, db, hashB, 0, "completed")
	addRow(t, db, hashB, 1, "downloading")
	got, err := s.Finished(t.Context(), []string{hashA, hashB})
	if err != nil {
		t.Fatal(err)
	}
	if !got[hashA] || got[hashB] {
		t.Errorf("finished = %v, want only the first torrent", got)
	}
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
	if _, err := none.Finished(t.Context(), nil); !errors.Is(err, ErrInvalid) {
		t.Errorf("nil Finished = %v", err)
	}
	s, db := newStore(t)
	_ = db.Close()
	if m, err := s.Get(t.Context(), nil); err != nil || len(m) != 0 {
		t.Errorf("nothing asked, nothing queried: %v %v", m, err)
	}
	if err := s.Add(t.Context(), nil); err != nil {
		t.Errorf("empty Add = %v", err)
	}
	if err := s.Add(t.Context(), []Delta{{InfoHash: hashA}}); err == nil {
		t.Error("Add on a closed pool must fail")
	}
	if _, err := s.Get(t.Context(), []string{hashA}); err == nil {
		t.Error("Get on a closed pool must fail")
	}
	if _, err := s.Finished(t.Context(), []string{hashA}); err == nil {
		t.Error("Finished on a closed pool must fail")
	}
}
