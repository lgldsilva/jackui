package transfer

import "path/filepath"

// hold is a set of paths some move is working on.
type hold struct{ paths []string }

// Hold records paths a move is about to need, from now until release is called
// (more than once is fine). Jobs record theirs on their own; this covers the time
// before there is one. A nil Tracker records nothing.
func (t *Tracker) Hold(paths ...string) (release func()) {
	h := &hold{}
	t.hold(h, paths)
	return func() { t.release(h) }
}

// MovingPaths returns both ends of every queued or running move, whoever owns it,
// for code that must not delete them. Never put it in a response: it holds other
// users' paths. A canceled job counts until it stopped touching files.
func (t *Tracker) MovingPaths() []string {
	if t == nil {
		return nil
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	var out []string
	for h := range t.holds {
		out = append(out, h.paths...)
	}
	return out
}

// Moves adds paths only known once the job was running (a destination).
func (j *Job) Moves(paths ...string) {
	if j != nil {
		j.tracker.hold(j.hold, paths)
	}
}

func (t *Tracker) hold(h *hold, paths []string) {
	if t == nil {
		return
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	t.holdLocked(h, paths)
}

func (t *Tracker) holdLocked(h *hold, paths []string) {
	for _, p := range paths {
		if p != "" {
			h.paths = append(h.paths, filepath.Clean(p))
		}
	}
	if len(h.paths) == 0 {
		return
	}
	if t.holds == nil {
		t.holds = map[*hold]struct{}{}
	}
	t.holds[h] = struct{}{}
}

func (t *Tracker) release(h *hold) {
	if t == nil {
		return
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	delete(t.holds, h)
}
