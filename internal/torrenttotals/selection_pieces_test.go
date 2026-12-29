package torrenttotals

import (
	"context"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/anacrolix/torrent/bencode"
	"github.com/anacrolix/torrent/metainfo"
	"github.com/lgldsilva/jackui/internal/streamer"
)

type selectionStore struct {
	*fakeStore
	files [][]int
}

func (s selectionStore) Rows(ctx context.Context, hashes []string) (map[string]Row, error) {
	rows, err := s.fakeStore.Rows(ctx, hashes)
	for hash, row := range rows {
		row.SelectedBytes, row.Finished, row.Selections = 16384, true, s.files
		rows[hash] = row
	}
	return rows, err
}

func TestRecorderSelectedPieces(t *testing.T) {
	dir := t.TempDir()
	s, err := streamer.NewOfflineForTesting(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Client().Close()
	const size = 16384
	piece := make([]byte, size)
	digest := metainfo.HashBytes(piece)
	info := metainfo.Info{Name: "pack", PieceLength: size, Pieces: append(digest[:], digest[:]...),
		Files: []metainfo.FileInfo{{Path: []string{"a"}, Length: size}, {Path: []string{"b"}, Length: size}}}
	ib, err := bencode.Marshal(info)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(filepath.Join(dir, "pack"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "pack", "b"), piece, 0o600); err != nil {
		t.Fatal(err)
	}
	mi := &metainfo.MetaInfo{InfoBytes: ib}
	if _, err := s.AddMetainfo(t.Context(), mi); err != nil {
		t.Fatal(err)
	}
	h := mi.HashInfoBytes()
	tor, _ := s.Client().Torrent(h)
	if err := tor.VerifyDataContext(t.Context()); err != nil {
		t.Fatal(err)
	}
	for end := time.Now().Add(3 * time.Second); !tor.PieceState(1).Complete && time.Now().Before(end); {
		time.Sleep(time.Millisecond)
	}
	if tor.PieceState(0).Complete || !tor.PieceState(1).Complete {
		t.Fatal("fixture needs only file b")
	}
	for _, tc := range []struct {
		files [][]int
		want  int64
	}{{[][]int{{0}}, 0}, {[][]int{{0, 1}}, 0}, {[][]int{{0}, {1}}, 60}, {[][]int{{-2}}, 0}} {
		b := newBench()
		b.r.source = FromStreamer(s)
		b.r.store = selectionStore{b.store, tc.files}
		b.step(0)
		b.step(time.Minute)
		b.flush(true)
		if got := b.store.sum(h.HexString()).SeedingSeconds; got != tc.want {
			t.Errorf("selections %v: seeded %ds, want %d", tc.files, got, tc.want)
		}
	}
}
