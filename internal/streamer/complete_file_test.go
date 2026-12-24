package streamer

import (
	"context"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/anacrolix/torrent/metainfo"

	"github.com/lgldsilva/jackui/internal/dbtest"
)

// cacheMetainfo stores the pack's .torrent so an add needs no swarm.
func (f packFixture) cacheMetainfo(t *testing.T, dir string) metainfo.Hash {
	t.Helper()
	h := f.mi.HashInfoBytes()
	if err := os.MkdirAll(filepath.Join(dir, ".metainfo"), 0o755); err != nil {
		t.Fatal(err)
	}
	out, err := os.Create(filepath.Join(dir, ".metainfo", h.HexString()+".torrent"))
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = out.Close() }()
	if err := f.mi.Write(out); err != nil {
		t.Fatal(err)
	}
	return h
}

// writeUnder lays the pack's files out below root; skip leaves files out.
func (f packFixture) writeUnder(t *testing.T, root string, skip ...int) {
	t.Helper()
	for i, fi := range f.info.UpvertedFiles() {
		if len(skip) > 0 && skip[0] == i {
			continue
		}
		p := filepath.Join(append([]string{root}, fi.BestPath()...)...)
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, f.content[i], 0o644); err != nil {
			t.Fatal(err)
		}
	}
}

func verified(t *testing.T, s *Streamer, h metainfo.Hash) {
	t.Helper()
	s.mu.Lock()
	tor := s.active[h].t
	s.mu.Unlock()
	if err := tor.VerifyDataContext(t.Context()); err != nil {
		t.Fatal(err)
	}
	time.Sleep(50 * time.Millisecond) // the last piece's verdict is published after its hash
}

func packMagnet(h metainfo.Hash) string { return "magnet:?xt=urn:btih:" + h.HexString() }

func requireWhole(t *testing.T, s *Streamer, h metainfo.Hash, index int, want []byte, path string) {
	t.Helper()
	got, err := s.CompleteFile(h, index)
	if err != nil {
		t.Fatalf("file %d: %v", index, err)
	}
	defer func() { _ = got.Close() }()
	b, err := io.ReadAll(got)
	if err != nil || string(b) != string(want) || got.Size != int64(len(want)) || got.Path != path {
		t.Fatalf("file %d: %q size %d path %q err %v; want %q at %q", index, b, got.Size, got.Path, err, want, path)
	}
}

func TestCompleteFileFromTheCache(t *testing.T) {
	s, dir := newRealStreamer(t)
	f := newPackFixture(t)
	h := f.cacheMetainfo(t, dir)
	if _, err := s.CompleteFile(h, 0); !errors.Is(err, ErrTorrentNotActive) {
		t.Fatalf("inactive: %v", err)
	}
	f.writeUnder(t, filepath.Join(dir, "Pack"), 2) // file 2 is still missing
	if _, err := s.EnsureActive(context.Background(), packMagnet(h)); err != nil {
		t.Fatal(err)
	}
	verified(t, s, h)
	// A finished file of an unfinished torrent. Piece 2 spans all three
	// files, so only the pieces before it are whole.
	if _, err := s.CompleteFile(h, 2); !errors.Is(err, ErrFileIncomplete) {
		t.Fatalf("incomplete file: %v", err)
	}
	for _, index := range []int{-2, -1, 3} {
		if _, err := s.CompleteFile(h, index); !errors.Is(err, ErrTorrentNotActive) {
			t.Fatalf("index %d: %v", index, err)
		}
	}
	f.writeUnder(t, filepath.Join(dir, "Pack"))
	verified(t, s, h)
	for i, want := range f.content {
		requireWhole(t, s, h, i, want, "")
	}
}

// A piece lost while a file is being read ends the read; nothing is asked
// from the swarm, which would leave the reader waiting forever.
func TestCompleteFileStopsAtALostPiece(t *testing.T) {
	s, dir := newRealStreamer(t)
	f := newPackFixture(t)
	h := f.cacheMetainfo(t, dir)
	f.writeUnder(t, filepath.Join(dir, "Pack"))
	if _, err := s.EnsureActive(context.Background(), packMagnet(h)); err != nil {
		t.Fatal(err)
	}
	verified(t, s, h)
	got, err := s.CompleteFile(h, 0)
	if err != nil {
		t.Fatal(err)
	}
	head := make([]byte, 16)
	if _, err := io.ReadFull(got, head); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "Pack", "a.mkv"), []byte("rotten"), 0o644); err != nil {
		t.Fatal(err)
	}
	verified(t, s, h)
	done := make(chan error, 1)
	go func() { _, err := io.ReadAll(got); done <- err }()
	select {
	case err := <-done:
		if !errors.Is(err, ErrFileIncomplete) {
			t.Fatalf("err = %v", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("the read waits for the swarm")
	}
	s.Drop(h)
	if _, err := s.CompleteFile(h, 1); err == nil {
		t.Fatal("served after the torrent was dropped")
	}
}

// Whoever serves the file must know when the bytes are somebody's download.
func TestCompleteFileNamesTheFolderItReads(t *testing.T) {
	f := newPackFixture(t)
	t.Run("in place", func(t *testing.T) {
		s, dir := newRealStreamer(t)
		h := f.cacheMetainfo(t, dir)
		base := t.TempDir()
		sanitize := func(n string) string { return strings.ToLower(n) }
		f.writeUnder(t, filepath.Join(base, "pack"))
		if _, err := s.EnsureActiveForDownload(context.Background(), packMagnet(h), DownloadStorageSpec{BaseDir: base, Sanitize: sanitize}); err != nil {
			t.Fatal(err)
		}
		verified(t, s, h)
		requireWhole(t, s, h, 1, f.content[1], filepath.Join(base, "pack", "sub", "b.srt"))
	})
	t.Run("relocated", func(t *testing.T) {
		s, dir := newRealStreamer(t)
		h := f.cacheMetainfo(t, dir)
		layout := f.driveLayout(t, nil, nil)
		s.SetFileLayoutResolver(func(metainfo.Hash, []string) map[int]string {
			return map[int]string{0: layout[0], 1: layout[1], 2: layout[2]}
		})
		if _, err := s.EnsureActive(context.Background(), packMagnet(h)); err != nil {
			t.Fatal(err)
		}
		verified(t, s, h)
		requireWhole(t, s, h, 2, f.content[2], layout[2])
		// A handle nobody recorded says nothing about whose bytes it reads.
		s.sources.forget(h)
		if _, err := s.CompleteFile(h, 2); err == nil {
			t.Fatal("served from an unknown source")
		}
	})
}

func TestCachedFilesListsWithoutActivating(t *testing.T) {
	s, dir := newRealStreamer(t)
	f := newPackFixture(t)
	if got := s.CachedFiles(f.mi.HashInfoBytes()); len(got) != 0 {
		t.Fatalf("unknown torrent: %v", got)
	}
	h := f.cacheMetainfo(t, dir)
	got := s.CachedFiles(h)
	if len(got) != 3 || got[0].Path != "Pack/a.mkv" || got[0].Size != 40 || !got[0].IsVideo || got[1].IsVideo || got[2].Index != 2 {
		t.Fatalf("files = %+v", got)
	}
	if _, err := s.GetUntouched(h); err == nil {
		t.Fatal("listing the files activated the torrent")
	}
	if (*Streamer)(nil).CachedFiles(h) != nil {
		t.Fatal("no streamer has no files")
	}
}

func TestIsPadding(t *testing.T) {
	for path, want := range map[string]bool{"Pack/.pad/12": true, ".pad/12": true, "Pack/a.mkv": false, "Pack/x/.pad/1": false, "Pack": false, "Packed/.pad/1": false} {
		if got := isPadding("Pack", path); got != want {
			t.Errorf("%s = %t", path, got)
		}
	}
}

// A torrent known only by the metadata database still lists its files.
func TestCachedFilesFallsBackToTheMetadataDatabase(t *testing.T) {
	cache, err := NewMetadataCache(dbtest.NewDB(t))
	if err != nil {
		t.Fatal(err)
	}
	h := metainfo.NewHashFromHex(strings.Repeat("ab", 20))
	info := &TorrentInfo{InfoHash: h.HexString(), Name: "Pack", Files: []FileInfo{
		{Index: 0, Path: "Pack/a.mkv", Size: 5, IsVideo: true}, {Index: 1, Path: "Pack/.pad/3", Size: 3}}}
	if err := cache.Set(context.Background(), info); err != nil {
		t.Fatal(err)
	}
	s, _ := newRealStreamer(t)
	s.cache = cache
	if got := s.CachedFiles(h); len(got) != 1 || got[0].Path != "Pack/a.mkv" || got[0].Size != 5 || !got[0].IsVideo {
		t.Fatalf("files = %+v", got)
	}
}

func TestCompleteFileStopsWhenTheTorrentIsDropped(t *testing.T) {
	s, dir := newRealStreamer(t)
	f := newPackFixture(t)
	h := f.cacheMetainfo(t, dir)
	f.writeUnder(t, filepath.Join(dir, "Pack"))
	if _, err := s.EnsureActive(context.Background(), packMagnet(h)); err != nil {
		t.Fatal(err)
	}
	verified(t, s, h)
	got, err := s.CompleteFile(h, 0)
	if err != nil {
		t.Fatal(err)
	}
	s.mu.Lock()
	s.active[h].t.Drop()
	s.mu.Unlock()
	_, err = got.Read(make([]byte, 8))
	if !errors.Is(err, ErrTorrentNotActive) {
		t.Fatalf("after the drop: %v", err)
	}
}

// A magnet nobody answers is dropped without ever being active: nothing may
// remember its handle, or a server that probes dead magnets grows forever.
func TestAFailedAddLeavesNoSourceBehind(t *testing.T) {
	s, err := newTestStreamer(t, Config{DataDir: t.TempDir(), MetadataWait: 50 * time.Millisecond})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(s.Close)
	if _, err := s.Add(context.Background(), "magnet:?xt=urn:btih:"+strings.Repeat("cd", 20)); err == nil {
		t.Fatal("the magnet has no peers and still resolved")
	}
	s.sources.mu.Lock()
	defer s.sources.mu.Unlock()
	if n := len(s.sources.byHash); n != 0 {
		t.Fatalf("%d handles kept after the add failed", n)
	}
}
