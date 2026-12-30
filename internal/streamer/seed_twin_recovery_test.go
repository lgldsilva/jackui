package streamer

import (
	"bytes"
	"fmt"
	"os"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	g "github.com/anacrolix/generics"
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
	h := f.otherTorrent(t)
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
		if !bytes.Equal(b, f.content[0][:1]) {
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

func TestTwinDoesNotReopenPartialSeed(t *testing.T) {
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
	if err := f.s.SetPeerLimit(f.old, 7); err != nil {
		t.Fatal(err)
	}
	f.s.mu.Lock()
	f.s.active[f.old].lastAccess = time.Now().Add(-time.Hour)
	f.s.mu.Unlock()
	for range 2 {
		f.sync(twinOwner)
	}
	if f.s.activeHandle(f.old) != seed || isClosed(seed) || f.s.PeerLimit(f.old) != 7 {
		t.Fatal("replacement changed the original seed")
	}
	if f.running() != nil || f.s.ReplacementStatus(f.old, twinOwner) != "incomplete" {
		t.Fatal("partial layout must wait for S")
	}
}

func largeTwinFixture(t *testing.T) *twinFixture {
	t.Helper()
	const count = 14_140
	f := newTwinFixture(t)
	if err := f.s.DropSeed(f.old); err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	piece := metainfo.HashBytes(make([]byte, count))
	f.info = &metainfo.Info{Name: "Pack", PieceLength: 16 << 10, Pieces: piece[:]}
	for i := range count {
		name := fmt.Sprintf("%05d", i)
		f.layout[i] = dir + "/" + name
		if err := os.WriteFile(f.layout[i], []byte{0}, 0600); err != nil {
			t.Fatal(err)
		}
		f.info.Files = append(f.info.Files, metainfo.FileInfo{Length: 1, Path: []string{name}})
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
	if err := f.s.dlPieceCompletion.Set(metainfo.PieceKey{InfoHash: f.old}, g.Some(true)); err != nil {
		t.Fatal(err)
	}
	if !f.s.StartLocalSeed(f.old, -2, func() bool { return true }) {
		t.Fatal("S did not start")
	}
	f.save(t)
	return f
}

func TestTwin14140FilesOpensOnceWithoutReading(t *testing.T) {
	f := largeTwinFixture(t)
	var stats atomic.Int32
	f.s.mountFS = boundedfs.NewWith(time.Second, func(path string) (os.FileInfo, error) {
		stats.Add(1)
		return os.Stat(path)
	}, os.Lstat)
	f.sync(twinOwner)
	tw := f.s.twinOf(f.old)
	if tw == nil || tw.t.BytesMissing() != 0 {
		t.Fatal("N did not start complete")
	}
	eventually(t, "started with left=0", func() bool { return f.starts(t) == 1 })
	f.sync(twinOwner)
	if f.running() != tw.t || f.starts(t) != 1 || stats.Load() != 14_140 || tw.storage.read.Load() != 0 {
		t.Fatalf("second tick: %d starts, %d stats, %d bytes read", f.starts(t), stats.Load(), tw.storage.read.Load())
	}
}
