package downloads

import (
	"context"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"sync/atomic"
	"testing"
	"time"

	"github.com/lgldsilva/jackui/internal/boundedfs"
)

func testSweeper(rows *[]completedPath, bfs *boundedfs.FS, roots ...string) *missingSweeper {
	return &missingSweeper{
		list:   func(context.Context) ([]completedPath, error) { return *rows, nil },
		roots:  func() []string { return roots },
		fs:     bfs,
		marks:  &missingFiles{},
		max:    100,
		budget: time.Minute,
		hung:   map[string]string{},
	}
}

func realFS() *boundedfs.FS { return boundedfs.NewWith(0, os.Stat, probeRoot) }

func writeFile(t *testing.T, p string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(p, []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
}

func TestMissingSweep_TwoSweepsThenClearsWhenBack(t *testing.T) {
	root := t.TempDir()
	writeFile(t, filepath.Join(root, "other", "keep.mkv"))
	row := completedPath{id: 1, path: filepath.Join(root, "Movie", "movie.mkv")}
	kept := completedPath{id: 2, path: filepath.Join(root, "other", "keep.mkv")}
	rows := []completedPath{row, kept}
	s := testSweeper(&rows, realFS(), "", "relative", root)
	ctx := context.Background()

	s.sweep(ctx)
	if s.marks.has(row) {
		t.Fatal("one sweep is not enough")
	}
	s.sweep(ctx)
	if !s.marks.has(row) || s.marks.has(kept) {
		t.Fatalf("missing=%v kept=%v after two sweeps", s.marks.has(row), s.marks.has(kept))
	}
	writeFile(t, row.path)
	s.sweep(ctx)
	if s.marks.has(row) {
		t.Fatal("the mark must clear as soon as the file is back")
	}
}

func TestMissingSweep_PartFileInTheCacheIsNotMissing(t *testing.T) {
	root := t.TempDir()
	row := completedPath{id: 1, path: filepath.Join(root, "a.mkv")}
	writeFile(t, row.path+partSuffix)
	rows := []completedPath{row}
	s := testSweeper(&rows, realFS(), root)
	s.sweep(context.Background())
	s.sweep(context.Background())
	if s.marks.has(row) {
		t.Fatal("a completed .part file is still there")
	}
}

func TestMissingSweep_NothingIsProvedWithoutTheRoot(t *testing.T) {
	base := t.TempDir()
	writeFile(t, filepath.Join(base, "sibling"))
	empty := filepath.Join(base, "unmounted")
	if err := os.Mkdir(empty, 0o755); err != nil {
		t.Fatal(err)
	}
	regular := filepath.Join(base, "sibling")
	for name, root := range map[string]string{
		"empty mount point": empty, "root gone": filepath.Join(base, "nope"), "root is a file": regular,
	} {
		// base is a present, wider root: the deepest one decides.
		rows := []completedPath{{id: 1, path: filepath.Join(root, "a.mkv")}, {id: 2, path: "/elsewhere/b.mkv"}}
		s := testSweeper(&rows, realFS(), base, root)
		s.sweep(context.Background())
		s.sweep(context.Background())
		if s.marks.has(rows[0]) || s.marks.has(rows[1]) {
			t.Errorf("%s: marked missing", name)
		}
	}
}

func TestMissingSweep_UnmountBetweenSweepsResets(t *testing.T) {
	rows := []completedPath{{id: 1, path: "/r/a"}}
	up := true
	bfs := boundedfs.NewWith(0,
		func(string) (os.FileInfo, error) { return nil, fs.ErrNotExist },
		func(string) (os.FileInfo, error) {
			if up {
				return nil, nil
			}
			return nil, errors.New("down")
		})
	s := testSweeper(&rows, bfs, "/r")
	for i, step := range []struct{ up, want bool }{{true, false}, {false, false}, {true, false}, {true, true}, {false, false}} {
		up = step.up
		s.sweep(context.Background())
		if got := s.marks.has(rows[0]); got != step.want {
			t.Fatalf("sweep %d (up=%v): missing=%v, want %v", i, step.up, got, step.want)
		}
	}
}

func TestMissingSweep_PermissionErrorIsNotMissing(t *testing.T) {
	rows := []completedPath{{id: 1, path: "/r/a"}}
	bfs := boundedfs.NewWith(0,
		func(string) (os.FileInfo, error) { return nil, fs.ErrPermission },
		func(string) (os.FileInfo, error) { return nil, nil })
	s := testSweeper(&rows, bfs, "/r")
	s.sweep(context.Background())
	s.sweep(context.Background())
	if s.marks.has(rows[0]) {
		t.Fatal("a permission error proves nothing")
	}
}

// A hung mount costs one timeout per sweep, not one per file, and does not
// keep the other roots from being checked.
func TestMissingSweep_HungMountIsBounded(t *testing.T) {
	release := make(chan struct{})
	var hung atomic.Int32
	bfs := boundedfs.NewWith(20*time.Millisecond,
		func(p string) (os.FileInfo, error) {
			if filepath.Dir(p) == "/fuse" {
				hung.Add(1)
				<-release
			}
			return nil, fs.ErrNotExist
		},
		func(string) (os.FileInfo, error) { return nil, nil })
	var rows []completedPath
	for i := range 50 {
		rows = append(rows, completedPath{id: i + 1, path: filepath.Join("/fuse", string(rune('A'+i)))})
	}
	local := completedPath{id: 99, path: "/disk/a"}
	rows = append(rows, local)
	s := testSweeper(&rows, bfs, "/fuse", "/disk")
	for range 4 {
		s.sweep(context.Background())
	}
	if n := hung.Load(); n != 1 {
		t.Fatalf("%d stats parked on a hung mount after 4 sweeps, want 1", n)
	}
	if s.marks.has(rows[0]) || !s.marks.has(local) {
		t.Fatalf("hung=%v local=%v", s.marks.has(rows[0]), s.marks.has(local))
	}
	// The mount answers again: its files are judged like any other.
	close(release)
	deadline := time.Now().Add(5 * time.Second)
	for !s.marks.has(rows[0]) {
		if time.Now().After(deadline) {
			t.Fatal("a recovered mount is never checked again")
		}
		s.sweep(context.Background())
		time.Sleep(time.Millisecond) // a tight loop can starve the stat it waits for
	}
}

func TestMissingSweep_CapRotatesAndRechecksSuspects(t *testing.T) {
	var statted []string
	present := map[string]bool{}
	bfs := boundedfs.NewWith(0,
		func(p string) (os.FileInfo, error) {
			if filepath.Ext(p) != partSuffix {
				statted = append(statted, p)
			}
			if present[p] {
				return nil, nil
			}
			return nil, fs.ErrNotExist
		},
		func(string) (os.FileInfo, error) { return nil, nil })
	var rows []completedPath
	for i := range 10 {
		r := completedPath{id: i + 1, path: "/r/" + string(rune('a'+i))}
		present[r.path] = i != 0 // only the first is gone
		rows = append(rows, r)
	}
	s := testSweeper(&rows, bfs, "/r")
	s.max = 4
	seen := map[string]int{}
	for range 4 {
		statted = nil
		s.sweep(context.Background())
		if len(statted) > s.max {
			t.Fatalf("%d files in one sweep, cap %d", len(statted), s.max)
		}
		for _, p := range statted {
			seen[p]++
		}
	}
	if len(seen) != len(rows) || seen["/r/a"] != 4 {
		t.Fatalf("covered %d/%d rows, suspect checked %d times: %v", len(seen), len(rows), seen["/r/a"], seen)
	}
	if !s.marks.has(rows[0]) {
		t.Fatal("suspect not marked")
	}
}

func TestMissingSweep_BudgetAndCancelKeepTheCursor(t *testing.T) {
	root := t.TempDir()
	writeFile(t, filepath.Join(root, "x"))
	rows := []completedPath{{id: 5, path: filepath.Join(root, "x")}}
	s := testSweeper(&rows, realFS(), root)
	s.healthyAt, s.budget = 3, -time.Second
	s.sweep(context.Background())
	if s.healthyAt != 3 {
		t.Fatalf("no time left: cursor moved to %d", s.healthyAt)
	}
	s.budget = time.Minute
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	s.sweep(ctx)
	if s.healthyAt != 3 {
		t.Fatalf("cancelled: cursor moved to %d", s.healthyAt)
	}
}

func TestMissingSweep_ListErrorChangesNothing(t *testing.T) {
	var rows []completedPath
	s := testSweeper(&rows, realFS())
	row := completedPath{id: 1, path: "/r/a"}
	s.marks.record(row, true)
	s.marks.record(row, true)
	s.list = func(context.Context) ([]completedPath, error) { return nil, errors.New("db down") }
	s.sweep(context.Background())
	if !s.marks.has(row) {
		t.Fatal("a failed list must not clear the marks")
	}
}

func TestMissingFiles_FollowsRowAndPath(t *testing.T) {
	m := &missingFiles{}
	old := completedPath{id: 1, path: "/r/old"}
	m.record(old, true)
	moved := completedPath{id: 1, path: "/r/new"}
	if m.record(moved, true) || m.has(moved) || m.has(old) {
		t.Fatal("a moved row starts clean")
	}
	if !m.record(moved, true) || !m.has(moved) {
		t.Fatal("second strike on the new path must mark it")
	}
	if m.record(moved, true) {
		t.Fatal("already missing: not news")
	}
	m.split(nil)
	if m.has(moved) || len(m.strikes) != 0 {
		t.Fatal("a deleted row's strikes must not stay in memory")
	}
}

func TestMissingSweep_LoopRunsOnTickAndStops(t *testing.T) {
	var rows []completedPath
	s := testSweeper(&rows, realFS())
	ran := make(chan struct{}, 1)
	s.list = func(context.Context) ([]completedPath, error) { ran <- struct{}{}; return nil, nil }
	ctx, cancel := context.WithCancel(context.Background())
	tick, done := make(chan time.Time), make(chan struct{})
	go func() { defer close(done); s.loop(ctx, tick) }()
	tick <- time.Time{}
	<-ran
	cancel()
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("the sweep did not stop")
	}
}

// End to end on the store: only completed, non-archived rows are looked at, the
// row itself is never changed, and FileMissing answers from memory.
func TestMissingSweep_StoreRows(t *testing.T) {
	st := newTestStore(t)
	ctx := context.Background()
	root := t.TempDir()
	writeFile(t, filepath.Join(root, "keep"))
	add := func(hash, status string) Download {
		d, err := st.Create(ctx, Download{UserID: 1, InfoHash: hash, Magnet: "m", Name: hash, FilePath: filepath.Join(root, hash), FileSize: 1})
		if err != nil {
			t.Fatal(err)
		}
		if err := st.SetStatus(ctx, 1, d.ID, status); err != nil {
			t.Fatal(err)
		}
		return *d
	}
	gone, queued, archived := add("h1", StatusCompleted), add("h2", StatusQueued), add("h3", StatusCompleted)
	if _, err := st.SetArchivedScoped(ctx, 1, archived.ID, false, true); err != nil {
		t.Fatal(err)
	}
	w := &Worker{store: st, downloadDir: root, extraRoots: func() []string { return []string{"/mnt/other"} }}
	if got := w.storageRoots(); len(got) != 4 || got[3] != "/mnt/other" {
		t.Fatalf("roots = %v", got)
	}
	s := w.newMissingSweeper()
	before, _ := st.Get(ctx, 1, gone.ID)
	s.sweep(ctx)
	s.sweep(ctx)
	for _, c := range []struct {
		id   int
		want bool
	}{{gone.ID, true}, {queued.ID, false}, {archived.ID, false}} {
		d, err := st.Get(ctx, 1, c.id)
		if err != nil {
			t.Fatal(err)
		}
		if st.FileMissing(*d) != c.want {
			t.Errorf("row %d missing=%v, want %v", c.id, !c.want, c.want)
		}
	}
	after, _ := st.Get(ctx, 1, gone.ID)
	if after.Status != before.Status || after.FilePath != before.FilePath || after.Error != before.Error {
		t.Fatalf("the sweep changed the row: %+v → %+v", before, after)
	}
	after.Status = StatusQueued // re-queued since the sweep: no longer missing
	if st.FileMissing(*after) || (*Store)(nil).FileMissing(*before) {
		t.Fatal("only a completed row can miss its file")
	}
	ctx, cancel := context.WithCancel(ctx)
	cancel()
	s.sweep(ctx) // the query fails; nothing changes
	if !st.FileMissing(*before) {
		t.Fatal("a cancelled sweep cleared the mark")
	}
}
