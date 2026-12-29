package downloads

import (
	"database/sql"
	"slices"
	"testing"

	_ "modernc.org/sqlite"
)

// Exercise the guarded updates independently of PostgreSQL and the scheduler.
func transitionStore(t *testing.T) *Store {
	t.Helper()
	db, err := sql.Open("sqlite", ":memory:")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })
	_, err = db.ExecContext(t.Context(), `CREATE TABLE downloads(id INTEGER PRIMARY KEY, user_id INTEGER, status TEXT, archived_at TEXT, error TEXT);
		INSERT INTO downloads VALUES(1,1,'paused',NULL,'paused by user'),(2,1,'downloading','today',''),(3,1,'downloading',NULL,'')`)
	if err != nil {
		t.Fatal(err)
	}
	s, err := New(db)
	if err != nil {
		t.Fatal(err)
	}
	return s
}

func TestStartMoveRequiresActiveRow(t *testing.T) {
	s := transitionStore(t)
	for _, id := range []int{1, 2, 3} {
		if ok, err := s.StartMove(t.Context(), 1, id); err != nil || ok != (id == 3) {
			t.Errorf("move #%d: %v, %v", id, ok, err)
		}
	}
	s = transitionStore(t)
	if ids, err := s.MoveGroup(t.Context(), []int{1, 2, 3}); err != nil || !slices.Equal(ids, []int{3}) {
		t.Errorf("move group: %v, %v", ids, err)
	}
}

func TestLastInitFailureRequiresActiveRow(t *testing.T) {
	s := transitionStore(t)
	w := NewWorker(WorkerConfig{Store: s})
	for _, id := range []int{1, 2, 3, 4} {
		setInitFailures(w, id, maxInitRetries-1)
		got := failInits(w, initFailure{msg: "permanent"}, Download{ID: id, UserID: 1})
		want := initOutcomeNone
		if id == 3 {
			want = initOutcomeFailed
		}
		if got != want {
			t.Errorf("outcome #%d: %v, want %v", id, got, want)
		}
	}
	var status, reason string
	if err := s.db.QueryRowContext(t.Context(), "SELECT status,error FROM downloads WHERE id=1").Scan(&status, &reason); err != nil || status != StatusPaused || reason != "paused by user" {
		t.Errorf("pause: %q %q, %v", status, reason, err)
	}
}
