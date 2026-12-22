package transmissionrpc

import "slices"

// pendingMoves are the ends of the moves (promotions) not settled yet. An entry
// is stored before its copy starts and outlives failures and restarts, and the
// copy drops each source file as it goes: until the entry is gone, what is left
// at the source and what already arrived are the only copies.
type pendingMoves struct {
	paths []string
	at    map[fileID]bool
}

func (r *dataRefs) readMoves() (pendingMoves, error) {
	paths, err := r.h.store.PendingMovePaths(rpcCtx())
	if err != nil {
		return pendingMoves{}, err
	}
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

// touches compares names only, for what was not there when the entries were read.
func (m pendingMoves) touches(path string) bool {
	return slices.ContainsFunc(m.paths, func(p string) bool { return within(path, p) || within(p, path) })
}
