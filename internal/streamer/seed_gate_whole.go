package streamer

import (
	"slices"

	"github.com/anacrolix/torrent"
)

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
