package streamer

import (
	"io"
	"os"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	g "github.com/anacrolix/generics"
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
	if got := calls.Load(); got != 1 || f.running() != nil {
		t.Fatalf("repeated %d stats", got)
	}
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

func TestTwinWaitsForAllInvalidatedSiblings(t *testing.T) {
	f := newTwinFixture(t)
	f.save(t)
	seed := f.s.activeHandle(f.old)
	for i, piece := range map[int]int{0: 0, 2: 3} {
		p := f.layout[i]
		if err := os.Truncate(p, 0); err != nil {
			t.Fatal(err)
		}
		seed.Piece(piece).UpdateCompletion()
		if err := os.WriteFile(p, f.content[i], 0600); err != nil {
			t.Fatal(err)
		}
	}
	var calls atomic.Int32
	f.s.mountFS = boundedfs.NewWith(time.Second, func(path string) (os.FileInfo, error) {
		calls.Add(1)
		return os.Stat(path)
	}, os.Lstat)
	f.sync(twinOwner)
	if !f.s.seedGateOf(seed).repair.incomplete() {
		t.Fatal("exceeded repair batch")
	}
	f.sync(twinOwner)
	if calls.Load() != 0 {
		t.Fatal("scanned the layout before S recovered")
	}
	eventually(t, "all negatives rechecked", func() bool { return !f.s.seedGateOf(seed).repair.incomplete() })
	f.sync(twinOwner)
	if f.running() == nil {
		t.Fatal("N did not recover")
	}
}

func TestTwinRechecksShortFileWithoutBoltVerdict(t *testing.T) {
	f := newTwinFixture(t)
	f.save(t)
	if err := f.s.DropSeed(f.old); err != nil {
		t.Fatal(err)
	}
	key := metainfo.PieceKey{InfoHash: f.old, Index: 2}
	if err := f.s.dlPieceCompletion.Set(key, g.None[bool]()); err != nil {
		t.Fatal(err)
	}
	if err := os.Truncate(f.layout[1], 0); err != nil {
		t.Fatal(err)
	}
	f.activate(t)
	seed := f.s.activeHandle(f.old)
	if state := seed.PieceState(2); !state.Ok || state.Complete {
		t.Fatalf("expected negative in S, got %+v", state)
	}
	if c, err := f.s.dlPieceCompletion.Get(key); err != nil || c.Ok {
		t.Fatalf("unexpected stored verdict: %+v %v", c, err)
	}
	if err := os.WriteFile(f.layout[1], f.content[1], 0600); err != nil {
		t.Fatal(err)
	}
	f.sync(twinOwner)
	if !seed.PieceState(2).Complete {
		t.Fatal("negative in S without Bolt verdict was skipped")
	}
	f.sync(twinOwner)
	if f.running() == nil {
		t.Fatal("N did not recover")
	}
}
