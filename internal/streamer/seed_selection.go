package streamer

import (
	"log"
	"time"

	"github.com/anacrolix/torrent"
	"github.com/anacrolix/torrent/metainfo"
	"github.com/anacrolix/torrent/storage"
)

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

// SeedSelection tells which finished files of a torrent to seed: those with a
// completed row, of any user, that is neither stopped nor archived.
type SeedSelection func(hash metainfo.Hash) (active func(fileIndex int) bool, err error)

// SetSeedSelection wires the downloads store. Without it every finished file is
// seeded. Wire it before SetFilePathResolver, like the layout resolver.
func (s *Streamer) SetSeedSelection(f SeedSelection) { s.seedSelection = f }

// activeFiles is hash's selection. When it cannot be read nothing is known to be
// stopped, and ok is false.
func (s *Streamer) activeFiles(hash metainfo.Hash) (active func(int) bool, ok bool) {
	all := func(int) bool { return true }
	if s.seedSelection == nil {
		return all, false
	}
	active, err := s.seedSelection(hash)
	if err != nil {
		log.Printf("streamer: seed selection of %s not read: %v", hash.HexString()[:8], err)
		return all, false
	}
	return active, true
}

// refreshSelection applies files stopped, archived or resumed since t started. It
// reports false, changing nothing, when the selection cannot be read.
func (s *Streamer) refreshSelection(t *torrent.Torrent, g *seedGate) bool {
	active, ok := s.activeFiles(t.InfoHash())
	if !ok {
		return false
	}
	if unchecked := g.reselect(t, active); len(unchecked) > 0 {
		go s.checkPieces(t, unchecked)
	}
	return true
}

// ShowFile offers what the cache has of f again. Call it right before f is
// downloaded: a hidden piece would be fetched from the peers once more.
func (s *Streamer) ShowFile(f *torrent.File) {
	if s != nil && f != nil {
		s.holdPieces(f.Torrent(), spanOf(f))()
	}
}

// holdPieces keeps span shown until the returned func is called.
func (s *Streamer) holdPieces(t *torrent.Torrent, span pieceSpan) (release func()) {
	g := s.seedGateOf(t)
	if g == nil {
		return func() {}
	}
	_, release = g.show(t, span)
	return release
}

// checkPieces hashes the given pieces, one torrent at a time like every check
// nobody waits for.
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

// hideUnselected runs on every gc tick: it applies a changed selection, and the
// pieces of files nobody selected that sat idle for activeReadGuard are no
// longer offered to the peers.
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
	readable := true // one failed read is enough: each may wait for a timeout
	for _, sd := range seeds {
		readable = readable && s.refreshSelection(sd.t, sd.g)
		sd.g.hide(sd.t, now.Add(-activeReadGuard))
	}
}
