package downloads

import (
	"errors"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/lgldsilva/jackui/internal/auth"
	"github.com/lgldsilva/jackui/internal/dbtest"
)

// together runs fns at the same time, rounds times, and stops at the first
// round where one fails.
func together(t *testing.T, rounds int, fns ...func() error) {
	t.Helper()
	for i := range rounds {
		errs := make([]error, len(fns))
		var wg sync.WaitGroup
		for n, fn := range fns {
			wg.Go(func() { errs[n] = fn() })
		}
		wg.Wait()
		if err := errors.Join(errs...); err != nil {
			t.Fatalf("round %d: %v", i, err)
		}
	}
}

func TestConcurrentQueueTop(t *testing.T) {
	s := newTestStore(t)
	top := func(hash string) func() error {
		return func() error {
			p := addReq(0, 1, 2)
			p.InfoHash, p.QueueTop = hash, true
			_, err := s.Add(t.Context(), p)
			return err
		}
	}
	for _, hash := range []string{"a1", "a2", "a3", "a4"} {
		if err := top(hash)(); err != nil {
			t.Fatal(err)
		}
	}
	together(t, 60, top("a1"), top("a3"), top("a2"))
}

// A torrent just added has no row the next add could wait for, and both would
// take the same place.
func TestQueueTopWaitsForAnAddInProgress(t *testing.T) {
	s := newTestStore(t)
	p := addReq(0)
	mustAddParams(t, s, p)
	p.QueueTop = true
	tx, err := s.db.BeginTx(t.Context(), nil)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = tx.Rollback() }()
	p.InfoHash = "b1"
	if _, err := s.addIn(t.Context(), tx, p); err != nil {
		t.Fatal(err)
	}
	second := make(chan error, 1)
	go func() {
		p := p
		p.InfoHash = "b2"
		_, err := s.Add(t.Context(), p)
		second <- err
	}()
	select {
	case err := <-second:
		t.Fatalf("the second add did not wait: %v", err)
	case <-time.After(500 * time.Millisecond):
	}
	if err := tx.Commit(); err != nil {
		t.Fatal(err)
	}
	if err := <-second; err != nil {
		t.Fatal(err)
	}
	if got, want := queue(t, s), []string{"b2", "b1", readdHash}; !slices.Equal(got, want) {
		t.Fatalf("queue = %v, want %v", got, want)
	}
}

// Everybody takes the rows in the same order: a writer that waits for the first
// one must not hold the last one yet.
func TestWritersTakeTheRowsInOrder(t *testing.T) {
	s := newTestStore(t)
	rows := mustAddParams(t, s, addReq(0, 1, 2, 3)).Rows
	var ids []int
	var progress []ProgressUpdate
	for _, d := range slices.Backward(rows) {
		ids = append(ids, d.ID)
		progress = append(progress, ProgressUpdate{ID: d.ID, UserID: 1, Bytes: 1})
	}
	ctx := t.Context()
	n := func(_ any, err error) error { return err }
	paused := addReq(3, 2, 1, 0)
	paused.Paused = true
	for name, w := range map[string]struct {
		from  string
		write func() error
	}{
		"paused batch":  {StatusDownloading, func() error { return n(s.Add(ctx, paused)) }},
		"progress":      {StatusDownloading, func() error { return s.UpdateProgressBatch(ctx, progress) }},
		"pause all":     {StatusDownloading, func() error { return n(s.SetStatusForUser(ctx, 1, StatusPaused)) }},
		"resume all":    {StatusPaused, func() error { return n(s.RequeueForUser(ctx, 1)) }},
		"pause some":    {StatusQueued, func() error { return n(s.SetStatusByIDs(ctx, 1, ids, StatusPaused)) }},
		"resume some":   {StatusPaused, func() error { return n(s.RequeueByIDs(ctx, 1, ids)) }},
		"stop seeding":  {StatusCompleted, func() error { return s.StopSeedByInfoHash(ctx, 1, readdHash) }},
		"wait":          {StatusDownloading, func() error { return n(s.RequeueWaiting(ctx, ids)) }},
		"disk full":     {StatusDownloading, func() error { return n(s.PauseDownloading(ctx, ids, "full")) }},
		"promote group": {StatusQueued, func() error { return n(s.PromoteGroup(ctx, ids)) }},
	} {
		t.Run(name, func(t *testing.T) {
			if _, err := s.db.ExecContext(ctx, `UPDATE downloads SET status=?`, w.from); err != nil {
				t.Fatal(err)
			}
			tx, err := s.db.BeginTx(ctx, nil)
			if err != nil {
				t.Fatal(err)
			}
			defer func() { _ = tx.Rollback() }()
			touch := func(d *Download) {
				t.Helper()
				if _, err := tx.ExecContext(ctx, `UPDATE downloads SET stalls=stalls WHERE id=?`, d.ID); err != nil {
					t.Fatal(err)
				}
			}
			touch(rows[0])
			done := make(chan error, 1)
			go func() { done <- w.write() }()
			select {
			case err := <-done:
				t.Fatalf("it did not wait for the first row: %v", err)
			case <-time.After(300 * time.Millisecond):
			}
			touch(rows[3])
			if err := tx.Commit(); err != nil {
				t.Fatal(err)
			}
			if err := <-done; err != nil {
				t.Fatal(err)
			}
		})
	}
}

func TestPriorityAndPlaceBelongToTheTorrent(t *testing.T) {
	s := newTestStore(t)
	mustAddParams(t, s, addReq(0, 1))
	other := addReq(0)
	other.InfoHash, other.Priority = "bb", PriorityHigh
	mustAddParams(t, s, other)
	if _, err := s.db.ExecContext(t.Context(), `UPDATE downloads SET status=?, completed_at=now() WHERE info_hash=? AND file_index=0`,
		StatusCompleted, readdHash); err != nil {
		t.Fatal(err)
	}
	// Only the finished file is named; the other one still waits.
	p := addReq(0)
	p.Priority, p.QueueTop = PriorityHigh, true
	mustAddParams(t, s, p)
	if got := queue(t, s); !slices.Equal(got, []string{readdHash, "bb"}) {
		t.Errorf("queue = %v", got)
	}
	// A file added later belongs to the same torrent.
	mustAddParams(t, s, addReq(5))
	list, err := s.List(t.Context(), 1)
	if err != nil || len(list) != 4 {
		t.Fatal(list, err)
	}
	for _, d := range list {
		if d.Priority != PriorityHigh {
			t.Errorf("file %d has priority %s", d.FileIndex, d.Priority)
		}
	}
}

func TestAddFindsTheTorrentWhateverTheCaseOfItsHash(t *testing.T) {
	upper, mixed := strings.ToUpper(readdHash), "AA"+readdHash[2:]
	for _, stored := range []string{readdHash, upper} { // see hashSpellings
		s := newTestStore(t)
		p := addReq(0)
		p.InfoHash, p.Category, p.DownLimit = upper, "films", new(int64(9))
		row := mustAddParams(t, s, p).Rows[0]
		if row.InfoHash != readdHash {
			t.Fatalf("stored as %s", row.InfoHash)
		}
		if _, err := s.db.ExecContext(t.Context(), `UPDATE downloads SET info_hash=?`, stored); err != nil {
			t.Fatal(err)
		}
		for _, asked := range []string{readdHash, upper, mixed} {
			again := addReq(0)
			again.InfoHash = asked
			if res := mustAddParams(t, s, again); res.Created != 0 || res.Rows[0].ID != row.ID {
				t.Errorf("stored %s, asked %s: %+v", stored, asked, res)
			}
			again.OnlyNew, again.Files = true, WholeTorrent()
			if res := mustAddParams(t, s, again); res.Created != 0 {
				t.Errorf("stored %s, asked %s: added again", stored, asked)
			}
		}
		if linked, err := s.CreateLinked(t.Context(), Download{UserID: 1, InfoHash: upper}, "/x", 1); err != nil || linked.ID != row.ID {
			t.Errorf("stored %s: linked %+v, %v", stored, linked, err)
		}
		if d := mustAddParams(t, s, addReq(1)).Rows[0]; d.Category != "films" {
			t.Errorf("stored %s: another file went to category %q", stored, d.Category)
		} else if err := s.Delete(t.Context(), 1, d.ID); err != nil {
			t.Fatal(err)
		}
		wantPrefs(t, s, 1, "9 -")
		if err := s.Delete(t.Context(), 1, row.ID); err != nil {
			t.Fatal(err)
		}
		wantPrefs(t, s, 1, "")
	}
}

// The add has the torrent's rows and still needs the user's own row for a new
// file; deleting the user takes that one first and then their downloads.
func TestDeletingAUserWaitsForTheirAdd(t *testing.T) {
	pool := dbtest.NewIsolatedDB(t)
	dbtest.SeedUsers(t, pool, 1)
	s, err := New(pool)
	if err != nil {
		t.Fatal(err)
	}
	users, err := auth.New(pool)
	if err != nil {
		t.Fatal(err)
	}
	mustAddParams(t, s, addReq(0))
	tx, err := s.db.BeginTx(t.Context(), nil)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = tx.Rollback() }()
	p := addReq(0, 1)
	if _, err := s.lockForAdd(t.Context(), tx, p); err != nil {
		t.Fatal(err)
	}
	done := make(chan error, 1)
	go func() { done <- users.DeleteUser(t.Context(), 1) }()
	select {
	case err := <-done:
		t.Fatalf("the delete did not wait: %v", err)
	case <-time.After(300 * time.Millisecond):
	}
	if _, err := s.addIn(t.Context(), tx, p); err != nil {
		t.Fatal(err)
	}
	if err := tx.Commit(); err != nil {
		t.Fatal(err)
	}
	if err := <-done; err != nil {
		t.Fatal(err)
	}
	if all, err := s.ListAll(t.Context()); err != nil || len(all) != 0 {
		t.Fatalf("%d rows outlive their user, %v", len(all), err)
	}
}

// Deleting the user reaches the downloads by its own route, not by id.
func TestDeletingAUserTakesTheRowsInOrder(t *testing.T) {
	pool := dbtest.NewIsolatedDB(t)
	dbtest.SeedUsers(t, pool, 1)
	s, err := New(pool)
	if err != nil {
		t.Fatal(err)
	}
	users, err := auth.New(pool)
	if err != nil {
		t.Fatal(err)
	}
	rows := mustAddParams(t, s, addReq(0, 1, 2, 3)).Rows
	ctx := t.Context()
	// The first row by id becomes the last one in the table and in its indexes.
	if _, err := s.db.ExecContext(ctx, `UPDATE downloads SET file_index=9 WHERE id=?`, rows[0].ID); err != nil {
		t.Fatal(err)
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = tx.Rollback() }()
	touch := func(d *Download) {
		t.Helper()
		if _, err := tx.ExecContext(ctx, `UPDATE downloads SET stalls=2 WHERE id=?`, d.ID); err != nil {
			t.Fatal(err)
		}
	}
	touch(rows[0])
	done := make(chan error, 1)
	go func() { done <- users.DeleteUser(ctx, 1) }()
	select {
	case err := <-done:
		t.Fatalf("it did not wait for the first row: %v", err)
	case <-time.After(300 * time.Millisecond):
	}
	touch(rows[3])
	if err := tx.Commit(); err != nil {
		t.Fatal(err)
	}
	if err := <-done; err != nil {
		t.Fatal(err)
	}
}
