package streamer

import (
	"context"
	"errors"
	"io"
	"testing"

	"github.com/anacrolix/torrent/metainfo"
	"github.com/anacrolix/torrent/storage"
)

// wholePiece can only be read through WriteTo.
type wholePiece struct{ storage.PieceImpl }

func (wholePiece) ReadAt([]byte, int64) (int, error) { return 0, errors.New("read in small chunks") }

func (wholePiece) WriteTo(w io.Writer) (int64, error) {
	n, err := w.Write(make([]byte, 16))
	return int64(n), err
}

type wholePieceClient struct{}

func (wholePieceClient) OpenTorrent(context.Context, *metainfo.Info, metainfo.Hash) (storage.TorrentImpl, error) {
	return storage.TorrentImpl{Piece: func(metainfo.Piece) storage.PieceImpl { return wholePiece{} }}, nil
}

// Regression: the write guards hid the storage's WriteTo, so hashing a piece
// opened and closed its file for every 32 KiB, on a Drive mount included.
func TestRelocatedStorage_HashesThroughTheStorageShortcut(t *testing.T) {
	info := &metainfo.Info{Name: "Pack", PieceLength: 16, Pieces: make([]byte, 3*20), Files: []metainfo.FileInfo{
		{Path: []string{"a"}, Length: 24}, {Path: []string{"b"}, Length: 24},
	}}
	relocated := newFileIndexSet()
	relocated.add(0)
	ti, err := readOnlyClient{inner: wholePieceClient{}, relocated: relocated}.OpenTorrent(context.Background(), info, metainfo.Hash{})
	if err != nil {
		t.Fatal(err)
	}
	for i, kind := range []string{"read-only", "border", "free"} {
		wt, ok := ti.Piece(info.Piece(i)).(io.WriterTo)
		if !ok {
			t.Fatalf("%s piece has no WriteTo", kind)
		}
		if n, err := wt.WriteTo(io.Discard); n != 16 || err != nil {
			t.Errorf("%s piece: hashed %d bytes, %v", kind, n, err)
		}
	}
}
