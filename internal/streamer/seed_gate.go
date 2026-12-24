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
// incomplete while nothing on this node uses it, whatever is on disk. So is a
// finished file whose rows were all stopped or archived (SeedSelection). Opening a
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
	selected []bool            // by piece: overlaps a file to seed
	files    map[int]pieceSpan // the relocated files
	cached   map[int]pieceSpan // the other files that were whole when hidden
	shown    map[int]time.Time // by piece: when it was last put to use
	open     map[pieceSpan]int // readers per piece range
}

// pieceSpan is the half-open piece range of a file.
type pieceSpan struct{ begin, end int }

// newSeedGate is the gate of a torrent whose relocated files are layout; active
// tells which of them to seed.
func newSeedGate(info *metainfo.Info, layout map[int]string, active func(int) bool) *seedGate {
	g := &seedGate{shown: map[int]time.Time{}, open: map[pieceSpan]int{}, files: map[int]pieceSpan{}, cached: map[int]pieceSpan{}}
	if info.PieceLength > 0 {
		for i, f := range info.UpvertedFiles() {
			if layout[i] != "" && f.Length > 0 {
				g.files[i] = pieceSpan{f.BeginPieceIndex(info.PieceLength), f.EndPieceIndex(info.PieceLength)}
			}
		}
	}
	g.selected = g.piecesOf(active, info.NumPieces())
	return g
}

func (g *seedGate) piecesOf(active func(int) bool, n int) []bool {
	var spans []pieceSpan
	for i, s := range g.files {
		if active(i) {
			spans = append(spans, s)
		}
	}
	return piecesIn(spans, n)
}

// reselect applies a changed selection to the running torrent. It returns the
// newly offered pieces whose data was never checked.
func (g *seedGate) reselect(t *torrent.Torrent, active func(int) bool) (unchecked []int) {
	g.use.Lock()
	defer g.use.Unlock()
	next := g.piecesOf(active, t.NumPieces())
	var changed []int
	g.mu.Lock()
	for i, sel := range next {
		if _, shown := g.shown[i]; sel != g.selected[i] && !shown {
			changed = append(changed, i)
		}
	}
	g.selected = next
	g.mu.Unlock()
	for _, i := range changed {
		t.Piece(i).UpdateCompletion()
		if !t.PieceState(i).Ok {
			unchecked = append(unchecked, i)
		}
	}
	return unchecked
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

// hiddenWhole is the files the engine takes for incomplete only because some
// piece of theirs is hidden: the finished ones, on disk when the torrent was
// opened, and those of the piece cache that were whole when they were hidden.
func (g *seedGate) hiddenWhole() map[int]bool {
	if g == nil {
		return nil
	}
	g.mu.Lock()
	defer g.mu.Unlock()
	out := map[int]bool{}
	for _, files := range []map[int]pieceSpan{g.files, g.cached} {
		for file, span := range files {
			if !g.offersAllLocked(span) {
				out[file] = true
			}
		}
	}
	return out
}

func (g *seedGate) offersAllLocked(span pieceSpan) bool {
	for i := span.begin; i < min(span.end, len(g.selected)); i++ {
		if _, shown := g.shown[i]; !shown && !g.selected[i] {
			return false
		}
	}
	return true
}

// rememberWhole notes, before the idle pieces are hidden, which files of the
// piece cache are whole. One already hidden in part keeps what was noted: only
// a piece it shares with a neighbour was shown since.
func (g *seedGate) rememberWhole(t *torrent.Torrent, idle []int) {
	hiding := make([]bool, t.NumPieces())
	for _, i := range idle {
		hiding[i] = true
	}
	for n, f := range t.Files() {
		span := spanOf(f)
		if _, relocated := g.files[n]; relocated || !slices.Contains(hiding[span.begin:span.end], true) {
			continue
		}
		g.mu.Lock()
		visible := g.offersAllLocked(span)
		g.mu.Unlock()
		if !visible {
			continue
		}
		whole := !slices.ContainsFunc(f.State(), func(p torrent.FilePieceState) bool { return !p.Complete })
		g.mu.Lock()
		if whole {
			g.cached[n] = span
		} else {
			delete(g.cached, n)
		}
		g.mu.Unlock()
	}
}

// touch records that piece i, not offered by the selection, was just put to use.
func (g *seedGate) touch(i int) {
	if g == nil {
		return
	}
	g.mu.Lock()
	defer g.mu.Unlock()
	if !g.selected[i] {
		g.shown[i] = time.Now()
	}
}

// show offers the pieces of span until release is called and they sit idle. It
// returns the ones whose data was never checked: the engine neither reads nor
// requests those before a hash check. Asking the storage again costs a stat per
// piece under the client lock, so it is done only for the pieces that were hidden.
func (g *seedGate) show(t *torrent.Torrent, span pieceSpan) (unchecked []int, release func()) {
	g.use.Lock()
	defer g.use.Unlock()
	now := time.Now()
	var fresh []int
	g.mu.Lock()
	g.open[span]++
	for i := span.begin; i < span.end; i++ {
		if _, shown := g.shown[i]; !shown && !g.selected[i] {
			fresh = append(fresh, i)
		}
		g.shown[i] = now
	}
	g.mu.Unlock()
	for _, i := range fresh {
		t.Piece(i).UpdateCompletion()
	}
	for i := span.begin; i < span.end; i++ {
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
// by wanted, so a hidden one would be downloaded again. A peer that was told of
// a piece and asks for it afterwards is disconnected by the engine, and learns
// the current pieces when it connects again.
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
	g.rememberWhole(t, idle)
	for _, i := range idle {
		t.Piece(i).SetPriority(types.PiecePriorityNone)
	}
	g.mu.Lock()
	var hidden []int
	for _, i := range idle {
		delete(g.shown, i)
		if !g.selected[i] {
			hidden = append(hidden, i)
		}
	}
	g.mu.Unlock()
	for _, i := range hidden {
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

// gatedPiece is a piece the engine only sees complete while the gate offers it.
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
	n := p.p.Length()
	return io.CopyN(w, io.NewSectionReader(p.PieceImpl, 0, n), n)
}
