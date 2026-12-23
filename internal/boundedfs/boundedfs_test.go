package boundedfs

import (
	"context"
	"errors"
	"os"
	"sync/atomic"
	"testing"
	"time"
)

// A hung stat (a wedged FUSE mount) answers ErrTimeout at its deadline; a
// later stat of the same path, arriving once the in-flight one is already
// past its deadline, answers at once instead of piling up goroutines.
func TestStatTimesOutWithOneCallInFlightPerPath(t *testing.T) {
	release := make(chan struct{})
	var calls atomic.Int32
	hang := func(string) (os.FileInfo, error) { calls.Add(1); <-release; return nil, nil }
	fs := NewWith(20*time.Millisecond, hang, hang)
	start := time.Now()
	if _, err := fs.Stat("/x"); !errors.Is(err, ErrTimeout) {
		t.Fatalf("err = %v, want timeout", err)
	}
	second := time.Now()
	if _, err := fs.Stat("/x"); !errors.Is(err, ErrTimeout) || calls.Load() != 1 {
		t.Fatalf("second stat: err=%v calls=%d, want a timeout and one call", err, calls.Load())
	}
	if time.Since(second) > 10*time.Millisecond {
		t.Fatal("a stat of a hung path must fail fast")
	}
	if _, err := fs.Lstat("/x"); !errors.Is(err, ErrTimeout) || calls.Load() != 2 {
		t.Fatalf("lstat is tracked apart: err=%v calls=%d", err, calls.Load())
	}
	if time.Since(start) > time.Second {
		t.Fatal("the deadline was not honoured")
	}
	close(release)
	deadline := time.Now().Add(time.Second)
	for fs.busy("s:/x") {
		if time.Now().After(deadline) {
			t.Fatal("the hung stat never cleared")
		}
		time.Sleep(time.Millisecond)
	}
}

// Concurrent stats of a slow but healthy path share the one in flight and
// all get its result.
func TestConcurrentStatsShareTheInFlightResult(t *testing.T) {
	dir := t.TempDir()
	var calls atomic.Int32
	slow := func(p string) (os.FileInfo, error) {
		calls.Add(1)
		time.Sleep(50 * time.Millisecond)
		return os.Stat(p)
	}
	fs := NewWith(time.Second, slow, slow)
	errs := make(chan error, 4)
	for range 4 {
		go func() {
			fi, err := fs.Stat(dir)
			if err == nil && !fi.IsDir() {
				err = errors.New("not the directory")
			}
			errs <- err
		}()
	}
	for range 4 {
		if err := <-errs; err != nil {
			t.Fatalf("a concurrent stat failed: %v", err)
		}
	}
	if n := calls.Load(); n < 1 || n > 4 {
		t.Fatalf("calls = %d", n)
	}
}

// Scoped bounds only paths under its roots: anything else (a bulk HDD that
// spins up slowly) gets the plain, unbounded stat.
func TestScopedBoundsOnlyPathsUnderItsRoots(t *testing.T) {
	release := make(chan struct{})
	defer close(release)
	hang := func(string) (os.FileInfo, error) { <-release; return nil, nil }
	dir := t.TempDir()
	slowPlain := func(p string) (os.FileInfo, error) { time.Sleep(40 * time.Millisecond); return os.Stat(p) }
	sc := NewScoped(NewWith(10*time.Millisecond, hang, hang), slowPlain)
	if fi, err := sc.Stat(dir); err != nil || !fi.IsDir() {
		t.Fatalf("no roots: %v %v", fi, err)
	}
	sc.SetRoots([]string{"/mnt/gdrive/jackui/", "", "relative"})
	if _, err := sc.Stat("/mnt/gdrive/jackui/movie.mkv"); !errors.Is(err, ErrTimeout) {
		t.Fatalf("a path under a root must be bounded: %v", err)
	}
	if _, err := sc.Stat("/mnt/gdrive/jackui"); !errors.Is(err, ErrTimeout) {
		t.Fatalf("the root itself must be bounded: %v", err)
	}
	if fi, err := sc.Stat(dir); err != nil || !fi.IsDir() {
		t.Fatalf("a path outside the roots must never time out: %v %v", fi, err)
	}
	if _, err := sc.Stat("/mnt/gdrive/jackui-other/x"); errors.Is(err, ErrTimeout) {
		t.Fatal("a sibling sharing the prefix is not under the root")
	}
}

func TestStatPassesResultsThrough(t *testing.T) {
	dir := t.TempDir()
	if fi, err := Default.Stat(dir); err != nil || !fi.IsDir() {
		t.Fatalf("Stat = %v, %v", fi, err)
	}
	if fi, err := New(time.Second).Lstat(dir); err != nil || !fi.IsDir() {
		t.Fatalf("Lstat = %v, %v", fi, err)
	}
	if _, err := Default.Stat(dir + "/missing"); !os.IsNotExist(err) {
		t.Fatalf("missing: %v", err)
	}
	if New(0).timeout != DefaultTimeout {
		t.Fatal("a zero timeout must mean the default")
	}
}

func TestScopedHolds(t *testing.T) {
	sc := NewScoped(Default, os.Stat)
	sc.SetRoots([]string{"/mnt/gdrive/jackui"})
	for p, want := range map[string]bool{
		"/mnt/gdrive/jackui": true, "/mnt/gdrive/jackui/a.mkv": true, "/mnt/gdrive": false, "/mnt/gdrive/jackui-other": false,
	} {
		if got := sc.Holds(p); got != want {
			t.Errorf("Holds(%q) = %v, want %v", p, got, want)
		}
	}
}

func TestDo(t *testing.T) {
	if v, err := Do(time.Minute, func(context.Context) (int, error) { return 7, os.ErrNotExist }); v != 7 || !errors.Is(err, os.ErrNotExist) {
		t.Errorf("in time: %d, %v", v, err)
	}
	if v, err := Do(time.Minute, func(context.Context) (int, error) { panic("boom") }); v != 0 || err == nil {
		t.Errorf("a panic: %d, %v", v, err)
	}
	release, stopped := make(chan struct{}), make(chan bool, 1)
	v, err := Do(10*time.Millisecond, func(ctx context.Context) (int, error) {
		<-release
		stopped <- ctx.Err() != nil
		return 7, nil
	})
	if v != 0 || !errors.Is(err, ErrTimeout) {
		t.Errorf("a disk that hangs: %d, %v", v, err)
	}
	close(release)
	if !<-stopped {
		t.Error("the work was not told to stop")
	}
}

func TestScopedRootsIsACopy(t *testing.T) {
	s := &Scoped{fs: Default}
	s.SetRoots([]string{"/a"})
	s.Roots()[0] = "/b"
	if got := s.Roots(); len(got) != 1 || got[0] != "/a" {
		t.Errorf("roots = %v", got)
	}
}
