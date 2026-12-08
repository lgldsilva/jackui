package boundedfs

import (
	"errors"
	"os"
	"sync/atomic"
	"testing"
	"time"
)

// A hung stat (a wedged FUSE mount) answers ErrTimeout at its deadline, and
// a second stat of the same path answers at once instead of piling up
// goroutines until the first one returns.
func TestStatTimesOutWithOneCallInFlightPerPath(t *testing.T) {
	release := make(chan struct{})
	var calls atomic.Int32
	hang := func(string) (os.FileInfo, error) { calls.Add(1); <-release; return nil, nil }
	fs := NewWith(20*time.Millisecond, hang, hang)
	start := time.Now()
	if _, err := fs.Stat("/x"); !errors.Is(err, ErrTimeout) {
		t.Fatalf("err = %v, want timeout", err)
	}
	if _, err := fs.Stat("/x"); !errors.Is(err, ErrTimeout) || calls.Load() != 1 {
		t.Fatalf("second stat: err=%v calls=%d, want an immediate timeout and one call", err, calls.Load())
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
