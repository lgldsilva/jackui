package streamer

import (
	"io"
	"net/url"
	"os"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/anacrolix/torrent/metainfo"
	"github.com/lgldsilva/jackui/internal/boundedfs"
)

func TestTwinWithdrawnDuringStatCannotAnnounce(t *testing.T) {
	f := newTwinFixture(t)
	f.save(t)
	started, release := make(chan struct{}), make(chan struct{})
	signal := sync.OnceFunc(func() { close(started) })
	unblock := sync.OnceFunc(func() { close(release) })
	defer unblock()
	f.s.mountFS = boundedfs.NewWith(time.Second, func(path string) (os.FileInfo, error) {
		signal()
		<-release
		return os.Stat(path)
	}, os.Lstat)
	f.s.SyncTwins(map[metainfo.Hash][]int64{f.old: {twinOwner}})
	select {
	case <-started:
	case <-time.After(time.Second):
		t.Fatal("stat not reached")
	}
	f.s.twinMu.Lock()
	job := f.s.twinJobs[f.old]
	f.s.twinMu.Unlock()
	f.sync()
	unblock()
	<-job.done
	if f.running() != nil || f.announces(f.again.HashInfoBytes()) != 0 {
		t.Fatal("announced after withdrawal")
	}
}

func TestTwinRetriesOnlyTheFailedStat(t *testing.T) {
	f := newTwinFixture(t)
	f.save(t)
	var calls atomic.Int32
	f.s.mountFS = boundedfs.NewWith(time.Second, func(path string) (os.FileInfo, error) {
		calls.Add(1)
		if path == f.layout[2] {
			return nil, os.ErrNotExist
		}
		return os.Stat(path)
	}, os.Lstat)
	f.sync(twinOwner)
	calls.Store(0)
	f.sync(twinOwner)
	if got := calls.Load(); got != 0 || f.running() != nil {
		t.Fatalf("repeated %d stats", got)
	}
	for _, delay := range []time.Duration{2, 4, 8, 16, 32, 60, 60} {
		retry := f.expirePackRetry()
		if retry.file != 2 || retry.delay != delay*time.Minute || time.Until(retry.next) < retry.delay-time.Second {
			t.Fatalf("retry %+v, want file 2 after %d minutes", retry, delay)
		}
		f.sync(twinOwner)
		if got := calls.Swap(0); got != 1 || f.running() != nil {
			t.Fatalf("did not probe failed file first: %d stats", got)
		}
	}
}

func (f *twinFixture) expirePackRetry() packRetry {
	f.s.mu.Lock()
	defer f.s.mu.Unlock()
	retry := &f.s.active[f.old].twinRetry
	prev := *retry
	retry.next = time.Time{}
	return prev
}

// Check the counter against the reader and the engine's WriteTo hash path.
func TestTwinReadCounterSeesBothPaths(t *testing.T) {
	f := newTwinFixture(t)
	f.save(t)
	f.sync(twinOwner)
	tw := f.s.twinOf(f.old)
	r := tw.t.NewReader()
	defer r.Close()
	if _, err := io.ReadFull(r, make([]byte, 1)); err != nil {
		t.Fatal(err)
	}
	before := tw.storage.read.Load()
	if before == 0 {
		t.Fatal("ReadAt not counted")
	}
	if err := tw.t.Piece(0).VerifyDataContext(t.Context()); err != nil {
		t.Fatal(err)
	}
	if n := tw.storage.read.Load() - before; n != f.info.PieceLength {
		t.Fatalf("WriteTo read %d bytes", n)
	}
}

func TestPrivateTwinIgnoresAllowedFallbackOnNextTick(t *testing.T) {
	f := newTwinFixture(t)
	u, err := url.Parse(publicTrackers[0][0])
	if err != nil {
		t.Fatal(err)
	}
	f.s.SetSeedTrackers([]string{"127.0.0.1", u.Hostname()})
	f.again.AnnounceList = append(f.again.AnnounceList, publicTrackers[0])
	f.save(t)
	f.sync(twinOwner)
	first := f.running()
	var calls atomic.Int32
	f.s.mountFS = boundedfs.NewWith(time.Second, func(path string) (os.FileInfo, error) {
		calls.Add(1)
		return os.Stat(path)
	}, os.Lstat)
	f.sync(twinOwner)
	if first == nil || first != f.running() || calls.Load() != 0 {
		t.Fatalf("healthy private N reopened with %d stats", calls.Load())
	}
}

func TestTwinBackoffSkipsMetainfo(t *testing.T) {
	f := newTwinFixture(t)
	f.save(t)
	if err := os.Rename(f.layout[0], f.layout[0]+".away"); err != nil {
		t.Fatal(err)
	}
	f.sync(twinOwner)
	if err := os.Rename(f.s.metainfoPath(f.old), f.s.metainfoPath(f.old)+".away"); err != nil {
		t.Fatal(err)
	}
	f.sync(twinOwner)
	if status := f.s.ReplacementStatus(f.old, twinOwner); status != "unavailable" {
		t.Fatalf("parsed metadata during backoff: %q", status)
	}
}

func TestIncompleteTwinDoesNotBlameCompleteOriginal(t *testing.T) {
	f := newTwinFixture(t)
	f.save(t)
	f.sync(twinOwner)
	tw := f.running()
	if err := tw.Piece(0).Storage().MarkNotComplete(); err != nil {
		t.Fatal(err)
	}
	tw.Piece(0).UpdateCompletion()
	f.sync(twinOwner)
	f.assertSeedComplete(t)
	if status := f.s.ReplacementStatus(f.old, twinOwner); status != "unavailable" {
		t.Fatalf("N lost its own piece, got %q", status)
	}
}

func (f *twinFixture) starts(t *testing.T) int {
	t.Helper()
	hash := f.again.HashInfoBytes()
	f.mu.Lock()
	defer f.mu.Unlock()
	n := 0
	for _, req := range f.requests {
		if req.hash == hash && req.event == "started" {
			if req.left != "0" {
				t.Fatalf("started with left=%s", req.left)
			}
			n++
		}
	}
	return n
}

func (f *twinFixture) failReadWithCachedStat(t *testing.T) *atomic.Int32 {
	t.Helper()
	f.save(t)
	f.sync(twinOwner)
	eventually(t, "first announce", func() bool { return f.starts(t) == 1 })
	tw := f.running()
	// Cached metadata stays good. Only the last byte of the request is missing.
	path := f.layout[1]
	cached, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	var stats atomic.Int32
	f.s.mountFS = boundedfs.NewWith(time.Second, func(p string) (os.FileInfo, error) {
		stats.Add(1)
		if p == path {
			return cached, nil
		}
		return os.Stat(p)
	}, os.Lstat)
	if err := os.Truncate(path, 5); err != nil {
		t.Fatal(err)
	}
	// Piece 2 starts at 32. Offset 11 is byte 3 of file 1.
	if _, err := tw.Piece(2).Storage().ReadAt(make([]byte, 3), 11); err == nil {
		t.Fatal("expected short read")
	}
	eventually(t, "N suspended", func() bool { return isClosed(tw) })
	return &stats
}

func TestTwinRetriesFailedReadBeforeStats(t *testing.T) {
	f := newTwinFixture(t)
	stats := f.failReadWithCachedStat(t)
	for _, delay := range []time.Duration{2, 4, 8, 16, 32, 60, 60} {
		f.sync(twinOwner)
		if f.running() != nil || stats.Load() != 0 || f.starts(t) != 1 {
			t.Fatal("retried the pack before the read recovered")
		}
		retry := f.expirePackRetry()
		if retry.file != 1 || retry.read.Start != 3 || retry.read.Length != 3 || retry.delay != delay*time.Minute {
			t.Fatalf("retry %+v", retry)
		}
		f.sync(twinOwner)
	}
	if stats.Load() != 0 || f.running() != nil {
		t.Fatal("rescanned with unreadable content")
	}
	if err := os.WriteFile(f.layout[1], f.content[1], 0600); err != nil {
		t.Fatal(err)
	}
	f.expirePackRetry()
	t.Run("probe waits for a slot", func(t *testing.T) {
		fillReadSlots(t)
		f.sync(twinOwner)
		if f.running() != nil || stats.Load() != 0 || !f.expirePackRetry().next.IsZero() {
			t.Fatal("saturation cleared or extended the pending retry")
		}
	})
	f.sync(twinOwner)
	eventually(t, "reannounced after successful probe", func() bool { return f.starts(t) == 2 })
	if f.running() == nil || f.expirePackRetry().delay != 0 || int(stats.Load()) != len(f.layout) {
		t.Fatal("did not reset after recovery")
	}
	f.assertSeedComplete(t)
}

func TestTwinReadSlotTimeoutIsNotAFileFailure(t *testing.T) {
	f := newTwinFixture(t)
	f.save(t)
	f.sync(twinOwner)
	tw := f.s.twinOf(f.old)
	tw.storage.timeout = 10 * time.Millisecond
	fillReadSlots(t)
	if _, err := tw.t.Piece(0).Storage().ReadAt(make([]byte, 1), 0); err == nil {
		t.Fatal("read should time out")
	}
	tw.t.Piece(0).UpdateCompletion()
	f.sync(twinOwner)
	if f.running() != tw.t || f.expirePackRetry().delay != 0 {
		t.Fatal("blamed the file for saturation")
	}
}

func fillReadSlots(t *testing.T) {
	t.Helper()
	for range cap(packReadSlots) {
		packReadSlots <- struct{}{}
		t.Cleanup(func() { <-packReadSlots })
	}
}
