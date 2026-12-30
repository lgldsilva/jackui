package streamer

import (
	"context"
	"io"
	"os"
	"strings"
	"sync"
	"sync/atomic"

	g "github.com/anacrolix/generics"
	"github.com/anacrolix/torrent"
	"github.com/anacrolix/torrent/metainfo"
	"github.com/anacrolix/torrent/segments"
	"github.com/anacrolix/torrent/storage"
	"github.com/lgldsilva/jackui/internal/boundedfs"
)

// Bound validation across packs, including the probes of previous failures.
var packStatSlots = make(chan struct{}, 4)

// Validate once per opening, before entering the client. Stop on the first failure.
func (s *Streamer) checkPack(ctx context.Context, seed *torrent.Torrent, files []metainfo.FileInfo, layout map[int]string) bool {
	gate := s.seedGateOf(seed)
	if gate == nil || ctx.Err() != nil {
		return false
	}
	stat := boundedfs.Default.Stat
	if s.mountFS != nil {
		stat = s.mountFS.Stat
	}
	valid := func(i int) bool {
		if files[i].Length == 0 {
			return true
		}
		select {
		case packStatSlots <- struct{}{}:
		case <-ctx.Done():
			return false
		}
		st, err := stat(layout[i])
		<-packStatSlots
		return err == nil && st.Mode().IsRegular() && st.Size() == files[i].Length
	}
	// Probe the last failure first, even when it was file 14,140.
	retry := int(gate.repair.failedFile.Load()) - 1
	if retry >= 0 && !valid(retry) {
		return false
	}
	failed := scanPack(ctx, len(files), func(i int) bool { return i == retry || valid(i) })
	gate.repair.failedFile.Store(int64(failed + 1))
	return failed < 0 && ctx.Err() == nil
}

func scanPack(ctx context.Context, n int, valid func(int) bool) int {
	var next, bad atomic.Int64
	var wg sync.WaitGroup
	for range min(4, n) {
		wg.Go(func() {
			for ctx.Err() == nil && bad.Load() == 0 {
				i := int(next.Add(1) - 1)
				if i >= n {
					return
				}
				if !valid(i) {
					bad.Store(int64(i + 1))
				}
			}
		})
	}
	wg.Wait()
	return int(bad.Load()) - 1
}

// Only for fully resolved, size-checked v1 layouts. Even OpenTorrent in the
// standard file backend probes links and creates empty files. Here neither
// OpenTorrent nor Completion touches the mount. Names in N are never paths.
type packStorage struct {
	layout     map[int]string
	completion *layoutCompletion
	index      segments.Index
	files      []metainfo.FileInfo
	read       atomic.Int64
}

func (s *Streamer) packStorage(info *metainfo.Info, hash metainfo.Hash, layout map[int]string) readOnlyClient {
	st := s.layoutClient(info, hash, layout)
	st.inner = &packStorage{layout: layout, completion: st.completion, index: info.FileSegmentsIndex(), files: info.UpvertedFiles()}
	return st
}

func (st *packStorage) OpenTorrent(_ context.Context, _ *metainfo.Info, hash metainfo.Hash) (storage.TorrentImpl, error) {
	return storage.TorrentImpl{Piece: func(p metainfo.Piece) storage.PieceImpl {
		return packPiece{st: st, p: p, key: metainfo.PieceKey{InfoHash: hash, Index: p.Index()}}
	}}, nil
}

type packPiece struct {
	st  *packStorage
	p   metainfo.Piece
	key metainfo.PieceKey
}

func (p packPiece) Completion() storage.Completion {
	c, err := p.st.completion.Get(p.key)
	if err != nil {
		return storage.Completion{Err: err}
	}
	return c
}

func (p packPiece) MarkComplete() error              { return p.st.completion.Set(p.key, g.Some(true)) }
func (p packPiece) MarkNotComplete() error           { return p.st.completion.Set(p.key, g.Some(false)) }
func (packPiece) WriteAt([]byte, int64) (int, error) { return 0, errRelocatedReadOnly }

func (p packPiece) ReadAt(b []byte, off int64) (n int, err error) {
	defer func() {
		p.st.read.Add(int64(n))
		if n < len(b) || err != nil {
			// A disappeared or short file invalidates only the piece actually read.
			// For N the verdict stays in its private session.
			_ = p.MarkNotComplete()
		}
	}()
	for i, e := range p.st.index.LocateIter(segments.Extent{Start: p.p.Offset() + off, Length: int64(len(b))}) {
		if e.Length == 0 {
			continue
		}
		dst := b[n : n+int(e.Length)]
		if strings.ContainsRune(p.st.files[i].Attr, 'p') {
			clear(dst)
			n += len(dst)
			continue
		}
		f, openErr := os.Open(p.st.layout[i])
		if openErr != nil {
			return n, openErr
		}
		count, readErr := f.ReadAt(dst, e.Start)
		_ = f.Close()
		n += count
		if readErr != nil {
			return n, readErr
		}
	}
	if n != len(b) {
		return n, io.ErrUnexpectedEOF
	}
	return n, nil
}
