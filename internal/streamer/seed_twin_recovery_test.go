package streamer

import (
	"bytes"
	"context"
	"fmt"
	"os"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/anacrolix/torrent/bencode"
	"github.com/anacrolix/torrent/metainfo"
	"github.com/lgldsilva/jackui/internal/boundedfs"
)

func (f *twinFixture) activate(t *testing.T) {
	t.Helper()
	if _, err := f.s.EnsureActive(t.Context(), "magnet:?xt=urn:btih:"+f.old.HexString()); err != nil {
		t.Fatal(err)
	}
}

func TestTwinStatDoesNotBlockPlaybackOrTick(t *testing.T) {
	f := newTwinFixture(t)
	f.save(t)
	other := newPackFixture(t)
	other.info.Name = "Other"
	raw, err := bencode.Marshal(other.info)
	if err != nil {
		t.Fatal(err)
	}
	mi := &metainfo.MetaInfo{InfoBytes: raw}
	h := mi.HashInfoBytes()
	f.s.SetFileLayoutResolver(func(hash metainfo.Hash, _ []string) map[int]string { return f.layout })
	if _, err := f.s.AddMetainfo(t.Context(), mi); err != nil {
		t.Fatal(err)
	}
	waitComplete(f.s.activeHandle(h))
	r, _, err := f.s.FileReader(h, 0)
	if err != nil {
		t.Fatal(err)
	}
	defer r.Close()
	entered, release := make(chan struct{}), make(chan struct{})
	unblock := sync.OnceFunc(func() { close(release) })
	defer unblock()
	var calls atomic.Int32
	f.s.mountFS = boundedfs.NewWith(5*time.Second, func(path string) (os.FileInfo, error) {
		if calls.Add(1) == 1 {
			close(entered)
		}
		<-release
		return os.Stat(path)
	}, os.Lstat)
	tick := func() { f.s.SyncTwins(map[metainfo.Hash][]int64{f.old: {twinOwner}}) }
	done := make(chan struct{})
	go func() { tick(); close(done) }()
	select {
	case <-entered:
	case <-time.After(time.Second):
		t.Fatal("opening bypassed bounded stat")
	}
	select {
	case <-done:
	case <-time.After(time.Second):
		t.Fatal("tick blocked")
	}
	progress := make(chan error, 1)
	go func() {
		tick()
		if err := f.s.Pause(h); err != nil {
			progress <- err
			return
		}
		b := make([]byte, 1)
		_, err := r.Read(b)
		if !bytes.Equal(b, other.content[0][:1]) {
			err = fmt.Errorf("unexpected byte %v", b)
		}
		progress <- err
	}()
	select {
	case err := <-progress:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(time.Second):
		t.Fatal("Pause/read blocked")
	}
	unblock()
	eventually(t, "twin started", func() bool { return f.s.twinOf(f.old) != nil })
	f.sync(twinOwner)
	if got := int(calls.Load()); got != len(f.layout) {
		t.Errorf("got %d stats for %d files", got, len(f.layout))
	}
}

func TestTwinReopensPartialSeedAfterReaderCloses(t *testing.T) {
	f := newTwinFixture(t)
	f.save(t)
	if err := f.s.DropSeed(f.old); err != nil {
		t.Fatal(err)
	}
	p := f.layout[1]
	if err := os.Rename(p, p+".gone"); err != nil {
		t.Fatal(err)
	}
	f.activate(t)
	seed, layout := f.s.relocatedSeed(f.old)
	if seed == nil || layout[1] != "" {
		t.Fatal("expected partial S")
	}
	if err := os.Rename(p+".gone", p); err != nil {
		t.Fatal(err)
	}
	reader := f.s.openReader(seed.Files()[0])
	f.s.mu.Lock()
	f.s.active[f.old].lastAccess = time.Now().Add(-time.Hour)
	f.s.mu.Unlock()
	f.sync(twinOwner)
	if isClosed(seed) || f.running() != nil {
		t.Fatal("replaced S under reader")
	}
	_ = reader.Close()
	eventually(t, "S initial check finished", func() bool { return !hashingSeed(seed) })
	f.sync(twinOwner)
	now, layout := f.s.relocatedSeed(f.old)
	if now == nil || now == seed || layout[1] != p {
		t.Fatal("did not restore complete S layout")
	}
	f.sync(twinOwner)
	if f.running() == nil {
		t.Fatal("N did not recover")
	}
	f.assertSeedComplete(t)
}

func TestTwinAndSeedRecoverTogether(t *testing.T) {
	f := newTwinFixture(t)
	f.save(t)
	f.sync(twinOwner)
	seed := f.s.activeHandle(f.old)
	twin := f.running()
	p := f.layout[1]
	if err := os.Rename(p, p+".gone"); err != nil {
		t.Fatal(err)
	}
	seed.Piece(2).UpdateCompletion()
	if seed.PieceState(2).Complete {
		t.Fatal("S still complete")
	}
	r := twin.Files()[1].NewReader()
	ctx, cancel := context.WithTimeout(t.Context(), 2*time.Second)
	defer cancel()
	r.SetContext(ctx)
	if _, err := r.Read(make([]byte, 1)); err == nil {
		t.Error("read missing file")
	}
	_ = r.Close()
	eventually(t, "N suspended", func() bool { return isClosed(twin) })
	if err := os.Rename(p+".gone", p); err != nil {
		t.Fatal(err)
	}
	// A different, complete piece is never rehashed.
	data := bytes.Clone(f.content[0])
	data[0]++
	if err := os.WriteFile(f.layout[0], data, 0600); err != nil {
		t.Fatal(err)
	}
	f.sync(twinOwner)
	if !seed.PieceState(2).Complete {
		t.Fatal("S did not recheck its missing piece")
	}
	f.sync(twinOwner)
	if f.running() == nil {
		t.Fatal("N did not resume")
	}
	f.assertSeedComplete(t)
}

func TestTwinEmptyFilesWithoutRowsThroughEnsureActive(t *testing.T) {
	f := newTwinFixture(t)
	if err := f.s.DropSeed(f.old); err != nil {
		t.Fatal(err)
	}
	for i := range 8 {
		f.info.Files = append(f.info.Files, metainfo.FileInfo{Path: []string{fmt.Sprintf("empty%d", i)}})
	}
	raw, err := bencode.Marshal(f.info)
	if err != nil {
		t.Fatal(err)
	}
	f.mi.InfoBytes = raw
	f.mu.Lock()
	f.old = f.mi.HashInfoBytes()
	f.mu.Unlock()
	f.again = f.reissue(t, nil)
	if err := f.s.writeCachedMetainfo(f.old, f.mi); err != nil {
		t.Fatal(err)
	}
	f.s.SetSeedSelection(func(metainfo.Hash) (func(int) bool, error) { return func(i int) bool { return i < 3 }, nil })
	f.activate(t)
	waitComplete(f.s.activeHandle(f.old))
	f.save(t)
	f.sync(twinOwner)
	if tw := f.running(); tw == nil || tw.BytesMissing() != 0 {
		t.Fatal("empty files prevented seeding")
	}
}

func TestTwinBadHashStaysIncompleteUntilRetry(t *testing.T) {
	f := newTwinFixture(t)
	f.save(t)
	seed := f.s.activeHandle(f.old)
	p := f.layout[0]
	if err := os.Truncate(p, 32); err != nil {
		t.Fatal(err)
	}
	seed.Piece(2).UpdateCompletion()
	bad := bytes.Clone(f.content[0])
	bad[39]++
	if err := os.WriteFile(p, bad, 0600); err != nil {
		t.Fatal(err)
	}
	f.sync(twinOwner)
	if seed.PieceState(2).Complete || f.running() != nil {
		t.Fatal("size alone restored a corrupt piece")
	}
	if err := os.WriteFile(p, f.content[0], 0600); err != nil {
		t.Fatal(err)
	}
	f.sync(twinOwner)
	if seed.PieceState(2).Complete {
		t.Fatal("rehashed during backoff")
	}
	repair := &f.s.seedGateOf(seed).repair
	repair.mu.Lock()
	retry := repair.pending[2]
	retry.next = time.Now()
	repair.pending[2] = retry
	repair.mu.Unlock()
	if retry.delay == 0 {
		t.Fatal("no retry scheduled")
	}
	f.sync(twinOwner)
	eventually(t, "a good hash restored S", func() bool { return f.s.verdictsKnown(seed) })
	f.sync(twinOwner)
	if f.running() == nil {
		t.Fatal("N still unavailable")
	}
}

func TestSeedRepairBatchAndBackoff(t *testing.T) {
	var repair seedRepair
	selected := make([]bool, repairBatch+2)
	for i := range selected {
		repair.record(i, true)
		selected[i] = i != 0
	}
	now := time.Now()
	first := repair.claim(now, selected)
	if len(first) != repairBatch {
		t.Fatalf("claimed %v", first)
	}
	if rest := repair.claim(now, selected); len(rest) != 1 || rest[0] == 0 {
		t.Fatalf("remaining %v", rest)
	}
	if len(repair.claim(now.Add(time.Minute), selected)) != 0 {
		t.Fatal("tried again after one tick")
	}
	second := repair.claim(now.Add(2*time.Minute), selected)
	if len(second) != repairBatch {
		t.Fatal("missing retries")
	}
	for _, i := range second {
		if repair.pending[i].delay != 4*time.Minute {
			t.Fatal("retry delay did not grow")
		}
	}
	repair.record(second[0], false)
	if _, ok := repair.pending[second[0]]; ok {
		t.Fatal("retry kept after success")
	}
}
