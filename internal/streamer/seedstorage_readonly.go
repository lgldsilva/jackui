package streamer

import (
	"context"
	"errors"
	"io"
	"sync"

	g "github.com/anacrolix/generics"
	"github.com/anacrolix/torrent/metainfo"
	"github.com/anacrolix/torrent/storage"
)

// errRelocatedReadOnly is returned for every chunk write into a relocated file.
var errRelocatedReadOnly = errors.New("relocated storage is read-only")

// readOnlyClient wraps the relocated (outside-DataDir) storage so anacrolix can
// only READ and verify the files that live there, never write to them. Those
// paths come from the downloads DB (completed bulk files, possibly dedup-linked
// or renamed); a piece that fails verification must not be "repaired" by peers
// writing straight into a file we do not own. Verified pieces still seed; failed
// ones stay incomplete. The write-error callback (write_errors.go) disables data
// download for the torrent on the first refused write and never retries this
// error by itself, so it stops requesting instead of looping.
//
// Only relocated files are locked: files the resolver did not map fall back to
// DataDir and remain writable, up to the piece they share with a relocated one
// (borderPiece), and gate keeps them out of the seed.
type readOnlyClient struct {
	inner      storage.ClientImpl
	completion *layoutCompletion
	readFailed func()
	relocated  *fileIndexSet
	layout     map[int]string
	gate       *seedGate
}

// layoutOf is the real path of each file st reads, nil unless st is relocated.
func layoutOf(st storage.ClientImpl) map[int]string {
	c, _ := st.(readOnlyClient)
	return c.layout
}

func (c readOnlyClient) OpenTorrent(ctx context.Context, info *metainfo.Info, h metainfo.Hash) (storage.TorrentImpl, error) {
	t, err := c.inner.OpenTorrent(ctx, info, h)
	if err != nil {
		return t, err
	}
	locked := lockedPieces(info, c.relocated)
	border := borderRanges(info, c.relocated, locked)
	wrap := func(p metainfo.Piece, pi storage.PieceImpl) storage.PieceImpl {
		stored := pi
		i := p.Index()
		if i >= 0 && i < len(locked) && locked[i] {
			pi = relocatedPiece{PieceImpl: pi, completion: c.completion, key: metainfo.PieceKey{InfoHash: h, Index: i}}
			if ranges := border[i]; ranges != nil {
				pi = borderPiece{pi, ranges}
			} else {
				pi = readOnlyPiece{pi}
			}
		}
		if c.readFailed != nil {
			pi = twinPiece{pi, c.readFailed}
		}
		return gatedPiece{pi, c.gate, p, stored}
	}
	if t.Piece != nil {
		inner := t.Piece
		t.Piece = func(p metainfo.Piece) storage.PieceImpl { return wrap(p, inner(p)) }
	}
	if t.PieceWithHash != nil {
		inner := t.PieceWithHash
		t.PieceWithHash = func(p metainfo.Piece, ph g.Option[[]byte]) storage.PieceImpl {
			return wrap(p, inner(p, ph))
		}
	}
	return t, nil
}

// Close forwards to the wrapped storage when it owns resources.
func (c readOnlyClient) Close() error {
	if cl, ok := c.inner.(interface{ Close() error }); ok {
		return cl.Close()
	}
	return nil
}

// lockedPieces marks every piece whose byte range overlaps a relocated file.
// A nil set locks nothing.
func lockedPieces(info *metainfo.Info, relocated *fileIndexSet) []bool {
	locked := make([]bool, info.NumPieces())
	pl := info.PieceLength
	if pl <= 0 || relocated == nil {
		return locked
	}
	var off int64
	for i, f := range info.UpvertedFiles() {
		if f.Length > 0 && relocated.has(i) {
			for p := off / pl; p <= (off+f.Length-1)/pl && p < int64(len(locked)); p++ {
				locked[p] = true
			}
		}
		off += f.Length
	}
	return locked
}

// The file backend trims oversized files on MarkComplete. Record only the
// verdict, including on border pieces that also cover writable cache bytes.
type relocatedPiece struct {
	storage.PieceImpl
	completion *layoutCompletion
	key        metainfo.PieceKey
}

func (p relocatedPiece) MarkComplete() error {
	return p.completion.Set(p.key, g.Some(true))
}

// A failed read need not change the file size. Report it even when a new
// stat would still give the engine a complete piece.
type twinPiece struct {
	storage.PieceImpl
	failed func()
}

func (p twinPiece) ReadAt(b []byte, off int64) (int, error) {
	n, err := p.PieceImpl.ReadAt(b, off)
	if n < len(b) || (err != nil && !errors.Is(err, io.EOF)) {
		p.failed()
	}
	return n, err
}

type readOnlyPiece struct{ storage.PieceImpl }

func (readOnlyPiece) WriteAt([]byte, int64) (int, error) { return 0, errRelocatedReadOnly }

// fileIndexSet is a small concurrency-safe set of torrent file indices.
type fileIndexSet struct {
	mu  sync.Mutex
	idx map[int]struct{}
}

func newFileIndexSet() *fileIndexSet { return &fileIndexSet{idx: map[int]struct{}{}} }

func (s *fileIndexSet) add(i int) {
	s.mu.Lock()
	s.idx[i] = struct{}{}
	s.mu.Unlock()
}

func (s *fileIndexSet) has(i int) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	_, ok := s.idx[i]
	return ok
}
