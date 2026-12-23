package downloadpurge

import "slices"

// pendingMoves are the ends of the file moves not settled yet: jobs of this
// process, and stored promotions. An entry of these is stored before its copy
// starts and outlives failures and restarts. A copy drops each source file as it
// goes: until it is over, what is left at the source and what already arrived are
// the only copies.
type pendingMoves struct {
	paths []string
	at    map[fileID]bool
}

func (r *dataRefs) readMoves() (pendingMoves, error) {
	// Jobs are listed on both sides of the table: a promotion that starts and fails
	// in between leaves its entry, one that starts later is a job by then.
	paths := r.p.movingPaths()
	stored, err := r.p.store.PendingMovePaths(r.reads())
	if err != nil {
		return pendingMoves{}, err
	}
	paths = append(append(paths, stored...), r.p.movingPaths()...)
	slices.Sort(paths)
	paths = slices.Compact(paths)
	m := pendingMoves{paths: paths, at: make(map[fileID]bool, len(paths))}
	for _, p := range paths {
		info, err := r.roots.stat(p)
		switch {
		case err == nil:
			m.at[idOf(info)] = true
		case !missing(err):
			return pendingMoves{}, err
		}
	}
	return m, nil
}

func (p *Purger) movingPaths() []string {
	if p.moves == nil {
		return nil
	}
	return p.moves.MovingPaths()
}

// touches compares names only, for what was not there when the entries were read.
func (m pendingMoves) touches(path string) bool {
	return slices.ContainsFunc(m.paths, func(p string) bool { return within(path, p) || within(p, path) })
}
