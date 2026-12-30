package streamer

import (
	"bytes"
	"context"
	"errors"
	"io"
	"os"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/anacrolix/torrent/bencode"
	"github.com/anacrolix/torrent/metainfo"
)

type stuckPackFile struct {
	packFile
	entered func()
	release chan struct{}
}

func (f stuckPackFile) ReadAt(b []byte, off int64) (int, error) {
	f.entered()
	<-f.release
	return f.packFile.ReadAt(b, off)
}

func blockPackReads(t *testing.T, st *packStorage) <-chan struct{} {
	t.Helper()
	entered, release := make(chan struct{}), make(chan struct{})
	t.Cleanup(func() { close(release) })
	notify := sync.OnceFunc(func() { close(entered) })
	st.open = func(path string) (packFile, error) {
		f, err := os.Open(path)
		return stuckPackFile{f, notify, release}, err
	}
	return entered
}

func (f *twinFixture) otherTorrent(t *testing.T) metainfo.Hash {
	t.Helper()
	other := newPackFixture(t)
	other.info.Name = "Other"
	raw, err := bencode.Marshal(other.info)
	if err != nil {
		t.Fatal(err)
	}
	mi := &metainfo.MetaInfo{InfoBytes: raw}
	f.s.SetFileLayoutResolver(func(metainfo.Hash, []string) map[int]string { return f.layout })
	if _, err := f.s.AddMetainfo(t.Context(), mi); err != nil {
		t.Fatal(err)
	}
	h := mi.HashInfoBytes()
	waitComplete(f.s.activeHandle(h))
	return h
}

func (f *twinFixture) stopAndRead(action string, h metainfo.Hash) error {
	switch action {
	case "drop":
		if err := f.s.DropSeed(f.old); err != nil {
			return err
		}
	case "pause":
		if err := f.s.Pause(f.old); err != nil {
			return err
		}
	case "archive":
		f.sync()
	case "undo":
		if _, err := f.s.SaveReplacement(f.old, twinOwner, f.mi); err != nil {
			return err
		}
		f.sync(twinOwner)
	}
	if err := f.s.Pause(h); err != nil {
		return err
	}
	r, _, err := f.s.FileReader(h, 0)
	if err != nil {
		return err
	}
	defer r.Close()
	b := make([]byte, len(f.content[0]))
	if _, err = io.ReadFull(r, b); err != nil {
		return err
	}
	if !bytes.Equal(b, f.content[0]) {
		return errors.New("wrong bytes from other torrent")
	}
	return nil
}

func TestBlockedTwinHashDoesNotHoldClient(t *testing.T) {
	for _, action := range []string{"drop", "pause", "archive", "undo"} {
		t.Run(action, func(t *testing.T) {
			f := newTwinFixture(t)
			h := f.otherTorrent(t)
			f.save(t)
			f.sync(twinOwner)
			tw := f.s.twinOf(f.old)
			entered := blockPackReads(t, tw.storage)
			go func() { _ = tw.t.Piece(0).VerifyDataContext(t.Context()) }()
			select {
			case <-entered:
			case <-time.After(time.Second):
				t.Fatal("hash did not reach mount")
			}
			done := make(chan error, 1)
			go func() { done <- f.stopAndRead(action, h) }()
			select {
			case err := <-done:
				if err != nil || isClosed(tw.t) != (action != "pause") {
					t.Fatalf("control or unrelated playback failed: %v", err)
				}
			case <-time.After(time.Second):
				t.Fatal("client stalled behind N")
			}
		})
	}
}

func TestTwinReadDeadlineSuspendsOnlyReplacement(t *testing.T) {
	for _, path := range []string{"ReadAt", "WriteTo"} {
		t.Run(path, func(t *testing.T) {
			f := newTwinFixture(t)
			f.save(t)
			f.sync(twinOwner)
			tw := f.s.twinOf(f.old)
			tw.storage.timeout = 100 * time.Millisecond
			entered := blockPackReads(t, tw.storage)
			p := tw.t.Piece(0).Storage()
			done := make(chan error, 1)
			go func() {
				var err error
				if path == "ReadAt" {
					_, err = p.ReadAt(make([]byte, 1), 0)
				} else {
					_, err = p.WriteTo(io.Discard)
				}
				done <- err
			}()
			select {
			case err := <-done:
				if !errors.Is(err, context.DeadlineExceeded) {
					t.Fatalf("read: %v", err)
				}
				select {
				case <-entered:
				default:
					t.Fatal("read never reached storage")
				}
			case <-time.After(time.Second):
				t.Fatal("read exceeded deadline")
			}
			eventually(t, "N suspended", func() bool { return isClosed(tw.t) })
			f.assertSeedComplete(t)
		})
	}
}

func TestPackHashOpensEachExtentOnce(t *testing.T) {
	const size = 4 << 20
	info := &metainfo.Info{PieceLength: size, Pieces: make([]byte, 20), Files: []metainfo.FileInfo{
		{Length: size / 2}, {Length: 1, ExtendedFileAttrs: metainfo.ExtendedFileAttrs{Attr: "p"}}, {Length: size/2 - 1},
	}}
	layout := map[int]string{0: t.TempDir() + "/first", 2: t.TempDir() + "/last"}
	want := bytes.Repeat([]byte{'a'}, size)
	want[size/2] = 0
	for i, path := range layout {
		if err := os.WriteFile(path, want[:info.Files[i].Length], 0600); err != nil {
			t.Fatal(err)
		}
	}
	st := new(Streamer).packStorage(info, metainfo.Hash{1}, layout)
	pack := st.inner.(*packStorage)
	pack.ctx = t.Context()
	var opens atomic.Int32
	pack.open = func(path string) (packFile, error) { opens.Add(1); return os.Open(path) }
	pack.failed = func() { t.Error("unexpected mount failure") }
	ti, err := st.OpenTorrent(t.Context(), info, metainfo.Hash{2})
	if err != nil {
		t.Fatal(err)
	}
	var got bytes.Buffer
	n, err := ti.Piece(info.Piece(0)).(io.WriterTo).WriteTo(&got)
	if err != nil || n != size || !bytes.Equal(got.Bytes(), want) || opens.Load() != 2 {
		t.Fatalf("hashed %d bytes with %d opens: %v", n, opens.Load(), err)
	}
}

type stuckPackStat struct {
	calls   atomic.Int32
	release chan struct{}
}

func (s *stuckPackStat) Stat(string) (os.FileInfo, error) {
	s.calls.Add(1)
	<-s.release
	return nil, os.ErrNotExist
}

func TestPackTimeoutKeepsSlotsUntilSyscallReturns(t *testing.T) {
	f := newTwinFixture(t)
	f.save(t)
	f.sync(twinOwner)
	tw := f.s.twinOf(f.old)
	// Keep exercising the same piece after timeout instead of suspending N.
	tw.storage.failed = func() {}
	tw.storage.timeout = 100 * time.Millisecond
	blockPackReads(t, tw.storage)
	p := tw.t.Piece(0).Storage()
	stat := &stuckPackStat{release: make(chan struct{})}
	defer close(stat.release)
	f.s.mountFS = stat
	for range 2 {
		ctx, cancel := context.WithTimeout(t.Context(), 100*time.Millisecond)
		var wg sync.WaitGroup
		for i := range 2 * cap(packStatSlots) {
			wg.Go(func() { f.s.validPackFile(ctx, string(rune('a'+i)), 1) })
		}
		for range 2 * cap(packReadSlots) {
			wg.Go(func() { _, _ = p.ReadAt(make([]byte, 1), 0) })
		}
		wg.Wait()
		cancel()
		if int(stat.calls.Load()) != cap(packStatSlots) || len(packReadSlots) != cap(packReadSlots) {
			t.Fatalf("stuck calls: %d stats, %d reads", stat.calls.Load(), len(packReadSlots))
		}
	}
}
