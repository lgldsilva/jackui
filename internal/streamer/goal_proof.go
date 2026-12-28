package streamer

import (
	"maps"
	"slices"
	"strings"
	"weak"

	"github.com/anacrolix/torrent"
	"github.com/anacrolix/torrent/metainfo"
	"github.com/lgldsilva/jackui/internal/seedgoal"
)

func GoalAnnounces(t *torrent.Torrent) bool {
	return slices.ContainsFunc(announcesOf(t), seedgoal.Amigos)
}

// GoalProof observes only an opening from LoadedTorrents. A baseline must not
// keep the opening (and all its storage) alive after replacement.
func (s *Streamer) GoalProof(l LoadedTorrent) seedgoal.Proof {
	t := l.Handle.t
	if t == nil || t.Info() == nil || t.Info().PieceLength <= 0 {
		return seedgoal.Proof{}
	}
	h := t.InfoHash()
	s.mu.Lock()
	relocated := s.relocatedTorrents[h]
	gate := s.seedGates[h]
	missing := s.active[h] != nil && s.active[h].t == t && s.active[h].ghost
	s.mu.Unlock()
	p := seedgoal.Proof{Missing: missing, Total: t.Length(), Paused: l.Paused, Amigos: GoalAnnounces(t)}
	if relocated != nil && relocated != t || relocated == t && gate == nil {
		return p
	}
	if relocated == nil {
		gate = nil
	}
	selection := goalSelection(gate)
	p.Lengths, p.Valid = goalCoverage(t.Info(), t.PieceStateRuns(), gate)
	p.Current = func() bool {
		if selection != goalSelection(gate) {
			return false
		}
		s.mu.Lock()
		defer s.mu.Unlock()
		e := s.active[h]
		return e != nil && e.t == t && !e.ghost && !e.paused && s.relocatedTorrents[h] == relocated && (relocated == nil || s.seedGates[h] == gate)
	}
	if p.Current() {
		p.Handle = weak.Make(t)
		p.Uploaded = l.Handle.Counters().Uploaded
	}
	return p
}

// Reselection replaces the entire slice under mu, even when spans still overlap.
func goalSelection(g *seedGate) *bool {
	if g == nil {
		return nil
	}
	g.mu.Lock()
	defer g.mu.Unlock()
	if len(g.selected) == 0 {
		return nil
	}
	return &g.selected[0]
}

func goalCoverage(info *metainfo.Info, runs torrent.PieceStateRuns, g *seedGate) (map[int]int64, map[int]bool) {
	var selected []bool
	var files map[int]pieceSpan
	if g != nil {
		g.mu.Lock()
		selected = slices.Clone(g.selected)
		files = maps.Clone(g.files)
		g.mu.Unlock()
	}
	bad := invalidPiecePrefix(runs, selected, g != nil)
	lengths := map[int]int64{}
	valid := map[int]bool{}
	for i, f := range info.UpvertedFiles() {
		if f.Length <= 0 || strings.Contains(f.Attr, "p") {
			continue
		}
		lengths[i] = f.Length
		span := pieceSpan{f.BeginPieceIndex(info.PieceLength), f.EndPieceIndex(info.PieceLength)}
		valid[i] = (g == nil || files[i] == span) && span.begin >= 0 && span.end > span.begin && span.end < len(bad) && bad[span.begin] == bad[span.end]
	}
	return lengths, valid
}

func invalidPiecePrefix(runs torrent.PieceStateRuns, selected []bool, gated bool) []int {
	bad := []int{0}
	for _, r := range runs {
		ok := r.Ok && r.Complete && !r.Checking && !r.Hashing && !r.QueuedForHash && !r.Marking && !r.MissingPieceLayerHash
		for range r.Length {
			i := len(bad) - 1
			n := bad[i]
			if !ok || gated && (i >= len(selected) || !selected[i]) {
				n++
			}
			bad = append(bad, n)
		}
	}
	return bad
}
