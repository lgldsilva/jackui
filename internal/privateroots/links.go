package privateroots

import (
	"errors"
	"path/filepath"
	"sync"
	"time"
)

// ErrTimeout: the disk did not say in time where a path leads.
var ErrTimeout = errors.New("the folder did not answer in time")

// linkTimeout matches boundedfs: a sleeping disk needs seconds to answer.
const linkTimeout = 5 * time.Second

// links follows symbolic links under a deadline, one resolution in flight per
// path (as boundedfs does for stats): a wedged mount parks one goroutine per
// path, not one per question.
type links struct {
	timeout time.Duration                // 0 is linkTimeout
	eval    func(string) (string, error) // nil is filepath.EvalSymlinks
	mu      sync.Mutex
	pending map[string]*lookup
}

type lookup struct {
	started time.Time
	done    chan struct{}
	real    string
	err     error
}

func (l *links) resolve(path string) (string, error) {
	timeout := l.timeout
	if timeout == 0 {
		timeout = linkTimeout
	}
	c := l.start(path)
	select {
	case <-c.done: // answered, whatever its age
		return c.real, c.err
	default:
	}
	left := timeout - time.Since(c.started)
	if left <= 0 {
		return "", ErrTimeout // the one in flight is hung
	}
	t := time.NewTimer(left)
	defer t.Stop()
	select {
	case <-c.done:
		return c.real, c.err
	case <-t.C:
		return "", ErrTimeout
	}
}

// start joins the resolution of path in flight, or begins one.
func (l *links) start(path string) *lookup {
	l.mu.Lock()
	defer l.mu.Unlock()
	if c := l.pending[path]; c != nil {
		return c
	}
	if l.pending == nil {
		l.pending = map[string]*lookup{}
	}
	eval := l.eval
	if eval == nil {
		eval = filepath.EvalSymlinks
	}
	c := &lookup{started: time.Now(), done: make(chan struct{})}
	l.pending[path] = c
	go func() {
		c.real, c.err = eval(path)
		l.mu.Lock()
		delete(l.pending, path)
		l.mu.Unlock()
		close(c.done)
	}()
	return c
}

// follow resolves the links of the deepest part of path that exists.
func (l *links) follow(path string) (string, error) {
	path = filepath.Clean(path)
	for p := path; ; p = filepath.Dir(p) {
		resolved, err := l.resolve(p)
		switch {
		case err == nil:
			rest, _ := filepath.Rel(p, path)
			return filepath.Join(resolved, rest), nil
		case errors.Is(err, ErrTimeout), p == filepath.Dir(p):
			return "", err
		}
	}
}
