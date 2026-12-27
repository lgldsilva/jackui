package seedgoal

import (
	"maps"
	"net/url"
	"slices"
	"time"
)

type Proof struct {
	Handle                  any
	Amigos, Paused, Missing bool
	Uploaded, Total         int64
	Lengths                 map[int]int64
	Valid                   map[int]bool
	Current                 func() bool
}

type Source struct {
	Key
	DownloadID, Total                            int64
	Initial, Activation                          bool
	Files                                        map[int]int64
	Index                                        int
	Size, Bytes                                  int64
	Started, Completed, Stop                     *time.Time
	Done, Archived, Paused, Failed, Linked, Gone bool
	Drive, Requested, SeedLink, Scoped           bool
	Name, Path                                   string
}

func Magnet(raw string) bool {
	u, err := url.Parse(raw)
	if err != nil || u.Scheme != "magnet" {
		return false
	}
	return slices.ContainsFunc(u.Query()["tr"], Amigos)
}

func (s Source) qualifies() bool {
	if s.Done {
		return s.Completed == nil || s.Completed.Unix() >= time.Date(2026, 9, 26, 3, 0, 0, 0, time.UTC).Unix()
	}
	return s.Started == nil || !s.Started.Before(time.Date(2026, 12, 7, 3, 0, 0, 0, time.UTC))
}

func (s Source) reason() string {
	switch {
	case s.Paused:
		return "paused"
	case s.Archived:
		return "archived"
	case s.Stop != nil:
		return "seed_stopped"
	case s.Drive && !s.Done:
		return ""
	case s.Drive && !s.Requested:
		return "seed_not_requested"
	case s.Failed && !s.Drive:
		return "download_error"
	case s.Drive && (!s.SeedLink || s.Failed):
		return "drive_failed"
	}
	return ""
}

var reasons = []string{"paused", "archived", "seed_stopped", "seed_not_requested", "download_error", "missing_files", "drive_failed", "unknown", ""}

func prefer(a, b string) string {
	if slices.Index(reasons, a) < slices.Index(reasons, b) {
		return a
	}
	return b
}

type selection struct {
	trusted, prior, earned, pending, active map[int]bool
	expansion, attached                     bool
	reason                                  string
}

func (s *selection) observe(g *goal, r Source) {
	if !r.qualifies() {
		return
	}
	if r.Index == -2 && r.Size > 0 {
		g.Total = r.Size
	}
	if r.Done {
		s.observeDone(g, r)
		r.Bytes = max(r.Bytes, r.Size)
	}
	for i, n := range r.Files {
		g.observeBytes(i, n, n)
	}
	g.observeBytes(r.Index, r.Bytes, r.Size)
	if r.Gone {
		return
	}
	s.attached = true
	why := r.reason()
	s.reason = prefer(s.reason, why)
	if !r.Done {
		s.pending[r.Index] = true
	} else if why == "" {
		s.active[r.Index] = true
	}
}

func (s *selection) observeDone(g *goal, r Source) {
	if r.Size > 0 {
		s.trusted[r.Index] = true
	}
	if !s.prior[r.Index] && !s.prior[-2] && !r.Linked {
		s.expansion = true
	}
	if r.Index != -2 || !g.Whole {
		s.earned[r.Index] = true
	}
}

func (g *goal) reset() {
	g.Generation++
	g.Uploaded = 0
	g.Seconds = 0
	g.Until = nil
	g.LastValid = nil
	g.Met = nil
	g.Unknown = false
	g.clearEpisode()
}

func (g *goal) clearEpisode() { g.Warned = 0; g.Stopped = nil; g.Reason = "" }

func (g *goal) expandWhole(s selection, p Proof) {
	if s.earned[-2] && len(p.Lengths) > 0 {
		g.Whole = true
		delete(s.earned, -2)
		for i, n := range p.Lengths {
			s.earned[i] = true
			g.observeBytes(i, n, n)
			s.trusted[i] = true
		}
	}
	if g.Whole {
		delete(s.pending, -2)
	} else if s.pending[-2] && len(p.Lengths) > 0 {
		delete(s.pending, -2)
		for i := range p.Lengths {
			s.pending[i] = true
		}
	}
}

func (g *goal) selectFiles(s selection, p Proof) {
	g.expandWhole(s, p)
	for i := range s.earned {
		delete(s.pending, i)
	}
	g.Selected = slices.Sorted(maps.Keys(s.earned))
	previous := g.Pending
	g.Pending = slices.Sorted(maps.Keys(s.pending))
	g.newPending = slices.ContainsFunc(g.Pending, func(i int) bool { return !containsIndex(previous, i) })
	g.Size = 0
	for _, i := range g.Selected {
		if i == -2 {
			g.Size = g.Total
			break
		}
		n := g.Progress[i]
		if n == 0 || !s.trusted[i] {
			g.Size = 0
			break
		}
		g.Size = sum(g.Size, n)
	}
	g.Eligible = partial(g.Progress.unique(), g.Total)
	if len(g.Selected) > 0 {
		g.Eligible = 2
	}
}

func (g *goal) selection(p Proof) selection {
	s := selection{trusted: map[int]bool{}, earned: map[int]bool{}, pending: map[int]bool{}, active: map[int]bool{}}
	for _, i := range g.Selected {
		s.earned[i] = true
		s.trusted[i] = g.Size > 0 || p.Lengths[i] > 0
	}
	s.prior = maps.Clone(s.earned)
	if g.Whole {
		s.prior[-2] = true
	} else if len(p.Lengths) > 0 && len(s.prior) >= len(p.Lengths) {
		whole := true
		for i := range p.Lengths {
			if !s.prior[i] {
				whole = false
				break
			}
		}
		if whole {
			g.Whole = true
			s.prior[-2] = true
		}
	}
	return s
}

func (b *batch) observedDownloads() map[int64]bool {
	seen := map[int64]bool{}
	for _, g := range b.goals {
		for _, id := range g.Initial {
			seen[id] = true
		}
		for _, id := range g.Incomplete {
			seen[id] = true
		}
	}
	return seen
}

func (g *goal) keepActivation(id int64, complete bool) {
	if complete {
		g.Initial = append(g.Initial, id)
	} else {
		g.Incomplete = append(g.Incomplete, id)
	}
}

// A pending row alone says nothing about its first verified observation.
func (g *goal) activations() map[int64]bool {
	initial := map[int64]bool{}
	for _, id := range g.Initial {
		initial[id] = true
	}
	for _, id := range g.Incomplete {
		initial[id] = false
	}
	g.Initial, g.Incomplete = nil, nil
	return initial
}

func (s *selection) merge(g *goal, rows []Source, p Proof) {
	initial := g.activations()
	for _, r := range rows {
		if complete, seen := initial[r.DownloadID]; seen {
			if r.Done {
				r.Linked = r.Linked || complete
			} else if !r.Gone {
				g.keepActivation(r.DownloadID, complete)
			}
		}
		if n := p.Lengths[r.Index]; n > 0 {
			r.Size = n
		}
		s.observe(g, r)
	}
}

func fold(g *goal, rows []Source, p Proof, now time.Time) bool {
	before := g.Progress.unique()
	s := g.selection(p)
	s.merge(g, rows, p)
	if p.Total > 0 {
		g.Total = p.Total
	}
	if s.expansion && len(g.Selected) > 0 {
		g.reset()
	}
	g.selectFiles(s, p)
	// New selections get their own inactivity window. Reattaching a detached
	// source or shrinking a pending set must not erase a stopped episode.
	if g.Progress.unique() > before || g.newPending && g.Removed == nil && len(g.Selected) > 0 {
		g.Growth = new(now)
		g.clearEpisode()
	}
	if s.attached {
		g.Removed = nil
	} else if g.Removed == nil {
		g.Removed = new(now)
	}
	return s.covered(g, p)
}

func (s selection) covered(g *goal, p Proof) bool {
	if p.Missing {
		s.reason = prefer(s.reason, "missing_files")
	}
	if p.Paused {
		s.reason = "paused"
	}
	g.Reason = s.reason
	valid := !p.Missing && p.Amigos && !p.Paused && p.Handle != nil && len(g.Selected) > 0 && len(g.Pending) == 0
	for _, i := range g.Selected {
		if i < 0 || !p.Valid[i] || (!s.active[i] && !s.active[-2]) {
			valid = false
		}
	}
	if !valid && g.Reason == "" {
		g.Reason = "unknown"
	}
	return valid
}
