package downloads

import (
	"errors"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"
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

// Whatever writes several rows of a torrent may meet any other writer of them.
func TestConcurrentWritersOfTheSameRows(t *testing.T) {
	s := newTestStore(t)
	files := make([]int, 40)
	for i := range files {
		files[i] = i
	}
	first := mustAddParams(t, s, addReq(files...)).Rows
	ids, progress := make([]int, 0, len(first)), []ProgressUpdate{}
	for _, d := range slices.Backward(first) {
		ids = append(ids, d.ID)
		progress = append(progress, ProgressUpdate{ID: d.ID, UserID: 1, Bytes: 1})
	}
	other := addReq(0)
	other.InfoHash = "bb"
	mustAddParams(t, s, other)
	reversed := slices.Clone(files)
	slices.Reverse(reversed)
	add := func(change func(*AddParams), files ...int) func() error {
		return func() error {
			p := addReq(files...)
			change(&p)
			_, err := s.Add(t.Context(), p)
			return err
		}
	}
	n := func(_ any, err error) error { return err }
	ctx := t.Context()
	for name, write := range map[string]func() error{
		"paused batch":  add(func(p *AddParams) { p.Paused = true }, reversed...),
		"progress":      func() error { return s.UpdateProgressBatch(ctx, progress) },
		"pause all":     func() error { return n(s.SetStatusForUser(ctx, 1, StatusPaused)) },
		"resume all":    func() error { return n(s.RequeueForUser(ctx, 1)) },
		"pause some":    func() error { return n(s.SetStatusByIDs(ctx, 1, ids, StatusPaused)) },
		"resume some":   func() error { return n(s.RequeueByIDs(ctx, 1, ids)) },
		"stop seeding":  func() error { return s.StopSeedByInfoHash(ctx, 1, readdHash) },
		"wait":          func() error { return n(s.RequeueWaiting(ctx, ids)) },
		"disk full":     func() error { return n(s.PauseDownloading(ctx, ids, "full")) },
		"promote group": func() error { return n(s.PromoteGroup(ctx, ids)) },
	} {
		t.Run(name, func(t *testing.T) {
			together(t, 12, write,
				add(func(*AddParams) {}, reversed...),
				add(func(p *AddParams) { p.InfoHash, p.QueueTop = "bb", true }, 0),
				func() error { return s.UpdateProgressBatch(ctx, progress) },
				func() error { return n(s.PromoteGroup(ctx, ids)) },
				func() error { return n(s.RequeueForUser(ctx, 1)) })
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
	for _, stored := range []string{readdHash, upper, mixed} {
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
