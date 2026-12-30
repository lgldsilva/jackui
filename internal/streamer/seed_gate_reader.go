package streamer

import (
	"context"
	"slices"
	"sync/atomic"

	"github.com/anacrolix/torrent"
)

// openReader is f.NewReader for a file that may be hidden from the seed: every
// reader of the streamer must come from here, or it would wait for the swarm to
// send again what the cache already has.
func (s *Streamer) openReader(f *torrent.File) torrent.Reader {
	t := f.Torrent()
	g := s.reserveReader(t)
	if g == nil {
		return f.NewReader()
	}
	unchecked, release := g.show(t, spanOf(f))
	s.mu.Lock()
	g.opening--
	s.mu.Unlock()
	ctx, stop := context.WithCancel(s.lifetimeCtx)
	r := &gatedReader{Reader: f.NewReader(), file: f, release: func() { stop(); release() }}
	r.moved(0)
	if len(unchecked) > 0 {
		go r.check(ctx, unchecked)
	}
	return r
}

// gatedReader keeps its file shown until it is closed.
type gatedReader struct {
	torrent.Reader
	file    *torrent.File
	release func()
	pos     int64
	piece   atomic.Int64 // the piece at pos
}

func (r *gatedReader) moved(pos int64) {
	r.pos = pos
	r.piece.Store((r.file.Offset() + pos) / r.file.Torrent().Info().PieceLength)
}

func (r *gatedReader) Read(p []byte) (int, error) {
	n, err := r.Reader.Read(p)
	r.moved(r.pos + int64(n))
	return n, err
}

func (r *gatedReader) ReadContext(ctx context.Context, p []byte) (int, error) {
	n, err := r.Reader.ReadContext(ctx, p)
	r.moved(r.pos + int64(n))
	return n, err
}

func (r *gatedReader) Seek(off int64, whence int) (int64, error) {
	pos, err := r.Reader.Seek(off, whence)
	if err == nil {
		r.moved(pos)
	}
	return pos, err
}

func (r *gatedReader) Close() error {
	defer r.release()
	return r.Reader.Close()
}

// check hashes the pieces whose data was never checked, from the read position
// on: the reader waits for them. So it does not queue behind the checks of other
// torrents (verifyLim), which may take hours.
func (r *gatedReader) check(ctx context.Context, unchecked []int) {
	t := r.file.Torrent()
	for len(unchecked) > 0 {
		at, _ := slices.BinarySearch(unchecked, int(r.piece.Load()))
		if at == len(unchecked) {
			at = 0
		}
		i := unchecked[at]
		unchecked = slices.Delete(unchecked, at, at+1)
		if !t.PieceState(i).Ok && t.Piece(i).VerifyDataContext(ctx) != nil {
			return
		}
	}
}

// Reserve before releasing s.mu. A layout repair cannot retire this handle
// between looking up its gate and registering the reader in g.open.
func (s *Streamer) reserveReader(t *torrent.Torrent) *seedGate {
	h := t.InfoHash()
	s.mu.Lock()
	defer s.mu.Unlock()
	g := s.seedGates[h]
	if g == nil || s.relocatedTorrents[h] != t {
		return nil
	}
	g.opening++
	return g
}
