package streamer

import (
	"io"
	"maps"
	"slices"
	"sync"
	"time"

	"github.com/anacrolix/torrent"
	"github.com/anacrolix/torrent/metainfo"
	"github.com/anacrolix/torrent/storage"
	"github.com/anacrolix/torrent/types"
)

// seedGate keeps what nobody selected out of a seed. A relocated torrent reads
// the selected files from their final place and every other file from the piece
// cache, where a file somebody played may be whole: reported complete, it would
// be announced and uploaded like the selected ones.
//
// A piece that holds no byte of a selected file is therefore reported
// incomplete while nothing on this node uses it, whatever is on disk. Opening a
// reader, downloading or verifying it shows it; hideUnselected hides it again
// once it is idle. While shown it is shared with the peers, as in any stream.
//
// A piece shared by a selected file and another one cannot be split: it is
// always offered, provided the other file's bytes are on disk to verify it.
type seedGate struct {
	// use serializes show and hide as a whole, engine calls included, so a piece
	// is never hidden or unwanted under a reader that just opened. The storage
	// callbacks, which run inside the engine, take only mu.
	use sync.Mutex

	mu       sync.Mutex
	selected []bool            // by piece: overlaps a selected file
	shown    map[int]time.Time // by piece: when it was last put to use
	open     map[pieceSpan]int // readers per piece range
}

// pieceSpan is the half-open piece range of a file.
type pieceSpan struct{ begin, end int }

func newSeedGate() *seedGate {
	return &seedGate{shown: map[int]time.Time{}, open: map[pieceSpan]int{}}
}

func (g *seedGate) setSelected(selected []bool) {
	if g == nil {
		return
	}
	g.mu.Lock()
	g.selected = selected
	g.mu.Unlock()
}

// offers reports whether piece i may be complete in the engine's eyes.
func (g *seedGate) offers(i int) bool {
	if g == nil {
		return true
	}
	g.mu.Lock()
	defer g.mu.Unlock()
	_, shown := g.shown[i]
	return shown || (i < len(g.selected) && g.selected[i])
}

// touch records that piece i was just put to use.
func (g *seedGate) touch(i int) {
	if g == nil {
		return
	}
	g.mu.Lock()
	g.shown[i] = time.Now()
	g.mu.Unlock()
}

// show offers the pieces of span until release is called and they sit idle. It
// returns the ones whose data was never checked: the engine neither reads nor
// requests those before a hash check.
func (g *seedGate) show(t *torrent.Torrent, span pieceSpan) (unchecked []int, release func()) {
	g.use.Lock()
	defer g.use.Unlock()
	now := time.Now()
	var fresh []int
	g.mu.Lock()
	g.open[span]++
	for i := span.begin; i < span.end; i++ {
		if _, shown := g.shown[i]; !shown {
			fresh = append(fresh, i)
		}
		g.shown[i] = now
	}
	g.mu.Unlock()
	for _, i := range fresh {
		t.Piece(i).UpdateCompletion()
		if !t.PieceState(i).Ok {
			unchecked = append(unchecked, i)
		}
	}
	return unchecked, sync.OnceFunc(func() { g.release(span) })
}

func (g *seedGate) release(span pieceSpan) {
	g.mu.Lock()
	defer g.mu.Unlock()
	if g.open[span]--; g.open[span] <= 0 {
		delete(g.open, span)
	}
	now := time.Now()
	for i := span.begin; i < span.end; i++ {
		if _, shown := g.shown[i]; shown {
			g.shown[i] = now
		}
	}
}

// hide stops wanting and offering the pieces idle since before cutoff, except
// those of a file being read or downloaded. A player leaves the pieces it went
// by wanted, so a hidden one would be downloaded again.
func (g *seedGate) hide(t *torrent.Torrent, cutoff time.Time) {
	g.use.Lock()
	defer g.use.Unlock()
	g.mu.Lock()
	var idle []int
	for i, at := range g.shown {
		if at.Before(cutoff) {
			idle = append(idle, i)
		}
	}
	busy := slices.Collect(maps.Keys(g.open))
	g.mu.Unlock()
	if len(idle) == 0 {
		return
	}
	for _, f := range t.Files() {
		if f.Priority() != types.PiecePriorityNone {
			busy = append(busy, spanOf(f))
		}
	}
	inUse := piecesIn(busy, t.NumPieces())
	idle = slices.DeleteFunc(idle, func(i int) bool { return inUse[i] })
	for _, i := range idle {
		t.Piece(i).SetPriority(types.PiecePriorityNone)
	}
	g.mu.Lock()
	for _, i := range idle {
		delete(g.shown, i)
	}
	g.mu.Unlock()
	for _, i := range idle {
		t.Piece(i).UpdateCompletion()
	}
}

func spanOf(f *torrent.File) pieceSpan { return pieceSpan{f.BeginPieceIndex(), f.EndPieceIndex()} }

func piecesIn(spans []pieceSpan, n int) []bool {
	in := make([]bool, n)
	for _, s := range spans {
		for i := s.begin; i < min(s.end, n); i++ {
			in[i] = true
		}
	}
	return in
}

// gatedPiece is a piece of files nobody selected.
type gatedPiece struct {
	storage.PieceImpl
	gate *seedGate
	p    metainfo.Piece
}

func (p gatedPiece) Completion() storage.Completion {
	if !p.gate.offers(p.p.Index()) {
		return storage.Completion{Ok: true}
	}
	return p.PieceImpl.Completion()
}

// MarkComplete shows the piece: the engine takes it as complete right after,
// without asking Completion. Touched last: a slow disk must not let hide forget
// the piece before the engine offers it.
func (p gatedPiece) MarkComplete() error {
	defer p.gate.touch(p.p.Index())
	return p.PieceImpl.MarkComplete()
}

// WriteTo keeps the wrapped storage's shortcut for hashing (it skips holes).
func (p gatedPiece) WriteTo(w io.Writer) (int64, error) {
	if wt, ok := p.PieceImpl.(io.WriterTo); ok {
		return wt.WriteTo(w)
	}
	return io.Copy(w, io.NewSectionReader(p.PieceImpl, 0, p.p.Length()))
}

// gateOf is the gate st was opened with, nil unless st is relocated.
func gateOf(st storage.ClientImpl) *seedGate {
	c, _ := st.(readOnlyClient)
	return c.gate
}

// setSeedGate records the gate of the relocated handle just added for hash.
func (s *Streamer) setSeedGate(hash metainfo.Hash, g *seedGate) {
	if g == nil {
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.seedGates == nil {
		s.seedGates = map[metainfo.Hash]*seedGate{}
	}
	s.seedGates[hash] = g
}

// seedGateOf is t's gate, nil when t does not read relocated files.
func (s *Streamer) seedGateOf(t *torrent.Torrent) *seedGate {
	h := t.InfoHash()
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.relocatedTorrents[h] != t {
		return nil
	}
	return s.seedGates[h]
}

// openReader is f.NewReader for a file that may be hidden from the seed: every
// reader of the streamer must come from here, or it would wait for the swarm to
// send again what the cache already has.
func (s *Streamer) openReader(f *torrent.File) torrent.Reader {
	g := s.seedGateOf(f.Torrent())
	if g == nil {
		return f.NewReader()
	}
	unchecked, release := g.show(f.Torrent(), spanOf(f))
	if len(unchecked) > 0 {
		go s.checkPieces(f.Torrent(), unchecked)
	}
	return &gatedReader{Reader: f.NewReader(), release: release}
}

// showPieces offers the given files again before a download or a check uses
// what the cache has of them.
func (s *Streamer) showPieces(t *torrent.Torrent, span pieceSpan) {
	if g := s.seedGateOf(t); g != nil {
		_, release := g.show(t, span)
		release()
	}
}

// checkPieces hashes the given pieces, one torrent at a time like every check.
func (s *Streamer) checkPieces(t *torrent.Torrent, pieces []int) {
	label := t.InfoHash().HexString()
	if !s.acquireVerify(s.lifetimeCtx, label) {
		return
	}
	defer s.releaseVerify(label)
	for _, i := range pieces {
		if t.PieceState(i).Ok {
			continue
		}
		if t.Piece(i).VerifyDataContext(s.lifetimeCtx) != nil {
			return
		}
	}
}

// hideUnselected runs on every gc tick: the pieces of files nobody selected
// that sat idle for activeReadGuard are no longer offered to the peers.
func (s *Streamer) hideUnselected(now time.Time) {
	type seed struct {
		t *torrent.Torrent
		g *seedGate
	}
	var seeds []seed
	s.mu.Lock()
	for h, g := range s.seedGates {
		// A torrent wanted as a whole has no unselected file.
		if e := s.active[h]; e != nil && e.t != nil && e.t == s.relocatedTorrents[h] && e.wholeWanted != e.t {
			seeds = append(seeds, seed{e.t, g})
		}
	}
	s.mu.Unlock()
	for _, sd := range seeds {
		sd.g.hide(sd.t, now.Add(-activeReadGuard))
	}
}

// gatedReader keeps its file shown until it is closed.
type gatedReader struct {
	torrent.Reader
	release func()
}

func (r *gatedReader) Close() error {
	defer r.release()
	return r.Reader.Close()
}
