package streamer

import (
	"bytes"
	"context"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"sync"
	"sync/atomic"
	"syscall"
	"testing"
	"time"

	"github.com/anacrolix/torrent"
	"github.com/anacrolix/torrent/storage"

	"github.com/lgldsilva/jackui/internal/torrenttest"
)

type faultFixture struct {
	s       *Streamer
	disk    *torrenttest.FailingStorage
	tor     *torrent.Torrent
	reports atomic.Int64
	last    atomic.Value // WriteFault
	magnet  string
	release func(error) // newHeldFixture only
}

func newFaultFixture(t *testing.T, diskErr error) *faultFixture {
	t.Helper()
	return newFixture(t, func(f *faultFixture) { f.disk.Fail(diskErr) })
}

// newHeldFixture returns once a chunk write is in flight, blocked in the storage.
func newHeldFixture(t *testing.T) *faultFixture {
	t.Helper()
	f := newFixture(t, func(f *faultFixture) {
		var once sync.Once
		release := f.disk.Hold()
		f.release = func(err error) { once.Do(func() { release(err) }) }
	})
	t.Cleanup(func() { f.release(nil) })
	f.wait(t, "a write in flight", func() bool { return f.disk.Held() > 0 })
	return f
}

func newFixture(t *testing.T, setup func(*faultFixture)) *faultFixture {
	t.Helper()
	src, dir := t.TempDir(), t.TempDir()
	file := filepath.Join(src, "movie.mkv")
	if err := os.WriteFile(file, bytes.Repeat([]byte("jackui"), 200_000), 0o600); err != nil {
		t.Fatal(err)
	}
	seed := torrenttest.NewSeeder(t, src, file)
	f := &faultFixture{disk: torrenttest.NewFailingStorage(dir), magnet: seed.Magnet}
	setup(f)
	s, err := NewLoopbackForTesting(dir, f.disk)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { s.client.Close() })
	s.SetWriteErrorHandler(func(wf WriteFault) { f.last.Store(wf); f.reports.Add(1) })
	seed.Feed(t, s.client)
	if _, err := s.Add(context.Background(), seed.Magnet); err != nil {
		t.Fatal(err)
	}
	f.s = s
	f.tor, _ = s.client.Torrent(seed.Hash)
	f.tor.DownloadAll()
	return f
}

func (f *faultFixture) wait(t *testing.T, what string, cond func() bool) {
	t.Helper()
	for deadline := time.Now().Add(15 * time.Second); !cond(); time.Sleep(5 * time.Millisecond) {
		if time.Now().After(deadline) {
			t.Fatalf("timed out waiting for %s", what)
		}
	}
}

// settle waits until no refused chunk is in flight. The engine reports each one
// on its own goroutine, so a retry made too early is stopped by an old error.
func (f *faultFixture) settle() {
	for last := int64(-1); last != f.disk.Failed(); time.Sleep(300 * time.Millisecond) {
		last = f.disk.Failed()
	}
}

func (f *faultFixture) complete() bool { return f.tor.BytesMissing() == 0 }

// A stream nobody resumes: the first refused chunk stops the data download and
// is reported once (no error loop), and the gc tick brings it back by itself
// once the disk shows free space.
func TestWriteFault_StreamStopsOnceAndRecoversWithSpace(t *testing.T) {
	f := newFaultFixture(t, syscall.ENOSPC)
	free := int64(0)
	f.s.faults.free = func(string) (int64, bool) { return free, true }
	f.wait(t, "the fault report", func() bool { return f.reports.Load() > 0 })
	time.Sleep(300 * time.Millisecond) // in-flight chunks fail too
	refused := f.disk.Failed()
	time.Sleep(300 * time.Millisecond)
	if n := f.reports.Load(); n != 1 {
		t.Fatalf("reported %d times, want once", n)
	}
	if now := f.disk.Failed(); now != refused {
		t.Fatalf("still writing after the stop: %d → %d refused chunks", refused, now)
	}
	wf := f.last.Load().(WriteFault)
	if wf.Hash != f.tor.InfoHash() || wf.Dir != f.s.cfg.DataDir || !errors.Is(wf.Err, syscall.ENOSPC) {
		t.Fatalf("fault = %+v", wf)
	}

	later := time.Now().Add(2 * writeRetryMin)
	f.disk.Fail(nil)
	f.s.retryFaultedWrites(later)
	time.Sleep(200 * time.Millisecond)
	if f.complete() {
		t.Fatal("retried while the disk still reports no space")
	}
	free = writeRetryFree
	f.s.retryFaultedWrites(time.Now()) // its wait has not elapsed yet
	if !f.s.faults.byHash[f.tor.InfoHash()].stopped {
		t.Fatal("retried before the wait elapsed")
	}
	f.s.retryFaultedWrites(later)
	f.wait(t, "the stream to finish", f.complete)
	f.s.retryFaultedWrites(later.Add(time.Hour))
	if n := len(f.s.faults.byHash); n != 0 {
		t.Fatalf("%d fault(s) kept after the recovery", n)
	}
}

// A disk that keeps failing is retried ever less often, never in a loop.
func TestWriteFault_BacksOffWhileItKeepsFailing(t *testing.T) {
	f := newFaultFixture(t, syscall.EIO)
	h := f.tor.InfoHash()
	want := writeRetryMin
	for i := int64(1); i <= 7; i++ {
		f.wait(t, "the fault report", func() bool { return f.reports.Load() >= i })
		f.settle()
		if n := f.reports.Load(); n != i {
			t.Fatalf("%d reports after %d faults", n, i)
		}
		f.s.faults.mu.Lock()
		got := f.s.faults.byHash[h].wait
		f.s.faults.mu.Unlock()
		if got != want {
			t.Fatalf("wait after fault %d = %v, want %v", i, got, want)
		}
		want = min(want*2, writeRetryMax)
		if i%2 == 0 {
			f.s.RetryWrites(h) // a resume counts as a retry too
			continue
		}
		f.s.retryFaultedWrites(time.Now().Add(time.Hour))
	}
}

func TestWriteFault_RetryWritesResumesAtOnce(t *testing.T) {
	f := newFaultFixture(t, syscall.EROFS)
	f.wait(t, "the fault report", func() bool { return f.reports.Load() == 1 })
	f.settle()
	f.disk.Fail(nil)
	f.s.RetryWrites(f.tor.InfoHash())
	f.wait(t, "the download to finish", f.complete)
}

// Relocated files refuse writes on purpose: no automatic retry. A dropped
// handle leaves no record behind.
func TestWriteFault_ReadOnlyIsPermanentAndDropForgets(t *testing.T) {
	f := newFaultFixture(t, errRelocatedReadOnly)
	f.wait(t, "the fault report", func() bool { return f.reports.Load() == 1 })
	if !f.last.Load().(WriteFault).ReadOnly {
		t.Error("the report does not say the refusal is by design")
	}
	if due := f.s.dueFaults(time.Now().Add(24 * time.Hour)); len(due) != 0 {
		t.Fatalf("a read-only refusal is due for a retry: %v", due)
	}
	f.tor.Drop()
	f.s.retryFaultedWrites(time.Now())
	if n := len(f.s.faults.byHash); n != 0 {
		t.Fatalf("%d fault(s) of a dropped torrent kept", n)
	}
	f.s.RetryWrites(f.tor.InfoHash()) // not loaded: no-op
	NewForTesting().RetryWrites(f.tor.InfoHash())
}

// The report names the directory the handle really writes to.
func TestWriteDirOf(t *testing.T) {
	s := NewForTesting()
	for want, st := range map[string]storage.ClientImpl{
		"/bulk":  s.downloadStorage(DownloadStorageSpec{BaseDir: "/bulk"}),
		"":       readOnlyClient{},
		"/cache": nil,
	} {
		if got := writeDirOf(st, "/cache"); got != want {
			t.Errorf("dir = %q, want %q", got, want)
		}
	}
}

// A write still in flight when its handle is dropped fails afterwards. That says
// nothing about the handle the torrent was added again on: it is neither
// stopped, nor reported, nor is its own fault forgotten.
func TestWriteFault_IgnoresADroppedHandle(t *testing.T) {
	f := newHeldFixture(t)
	if err := f.s.drop(f.tor.InfoHash(), true); err != nil {
		t.Fatal(err)
	}
	f.disk.Unhold()
	f.disk.Fail(syscall.EIO)
	old := f.tor
	if _, err := f.s.Add(context.Background(), f.magnet); err != nil {
		t.Fatal(err)
	}
	f.tor, _ = f.s.client.Torrent(old.InfoHash())
	if f.tor == old {
		t.Fatal("the handle was not replaced")
	}
	f.tor.DownloadAll()
	f.wait(t, "the new handle's own fault", func() bool { return f.reports.Load() == 1 })
	f.settle()

	f.release(fs.ErrClosed)
	time.Sleep(300 * time.Millisecond)

	if n := f.reports.Load(); n != 1 {
		t.Fatalf("%d reports, want only the new handle's", n)
	}
	if wf := f.last.Load().(WriteFault); wf.Torrent != f.tor {
		t.Fatal("the report names another handle")
	}
	f.s.faults.mu.Lock()
	cur := f.s.faults.byHash[old.InfoHash()]
	f.s.faults.mu.Unlock()
	if cur == nil || cur.t != f.tor || !cur.stopped {
		t.Fatalf("the new handle's fault was overwritten: %+v", cur)
	}
	f.disk.Fail(nil)
	f.s.retryFaultedWrites(time.Now().Add(time.Hour))
	f.wait(t, "the new handle to finish", f.complete)
}

// Opening a stopped stream again retries at once, unless it could only fail.
func TestWriteFault_ReopeningTheStreamRetries(t *testing.T) {
	f := newFaultFixture(t, syscall.ENOSPC)
	free := int64(0)
	f.s.faults.free = func(string) (int64, bool) { return free, true }
	f.wait(t, "the fault report", func() bool { return f.reports.Load() == 1 })
	f.settle()
	f.disk.Fail(nil)
	open := func() {
		t.Helper()
		if _, err := f.s.Add(context.Background(), f.magnet); err != nil {
			t.Fatal(err)
		}
	}
	open()
	if !f.s.faults.byHash[f.tor.InfoHash()].stopped {
		t.Fatal("retried on a disk that is still full")
	}
	free = writeRetryFree
	open()
	f.wait(t, "the stream to finish", f.complete)
}

// The minute tick is what brings a stopped stream back when nobody opens it.
func TestGCTick_RetriesFaultedWrites(t *testing.T) {
	f := newFaultFixture(t, syscall.EIO)
	f.s.cfg.IdleTimeout = 24 * time.Hour
	f.wait(t, "the fault report", func() bool { return f.reports.Load() == 1 })
	f.settle()
	f.disk.Fail(nil)
	f.s.gcTick(time.Now().Add(2 * writeRetryMin))
	f.wait(t, "the stream to finish", f.complete)
}
