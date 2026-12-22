// Package boundedfs runs filesystem stats with a deadline. Paths on a FUSE
// mount (the rclone Drive mount) can hang a stat indefinitely when the mount
// wedges; callers on hot paths (torrent activation, stream resolution, the
// Drive seed reconciler) must not hang with it. Only Drive paths are bounded
// (Scoped): a slow local disk is waited for.
package boundedfs

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"
)

// ErrTimeout is returned when a stat did not answer within the deadline, or
// when an earlier stat of the same path is still hung.
var ErrTimeout = errors.New("stat timed out")

// DefaultTimeout bounds one stat.
const DefaultTimeout = 5 * time.Second

// StatFunc is os.Stat or os.Lstat.
type StatFunc func(string) (os.FileInfo, error)

// FS runs stats under a deadline with one stat in flight per path: callers
// arriving while it runs wait for its result (within what is left of its
// deadline), and once it is past its deadline (hung) they fail at once. A
// wedged mount costs one parked goroutine per path, not one per call.
type FS struct {
	timeout     time.Duration
	stat, lstat StatFunc
	mu          sync.Mutex
	pending     map[string]*call
}

// call is one stat in flight; done closes when fi/err are set.
type call struct {
	started time.Time
	done    chan struct{}
	fi      os.FileInfo
	err     error
}

// Default is the process-wide FS over os.Stat/os.Lstat.
var Default = New(DefaultTimeout)

// New returns an FS over os.Stat/os.Lstat; timeout <= 0 means DefaultTimeout.
func New(timeout time.Duration) *FS { return NewWith(timeout, os.Stat, os.Lstat) }

// NewWith is New with the stat functions supplied (tests).
func NewWith(timeout time.Duration, stat, lstat StatFunc) *FS {
	if timeout <= 0 {
		timeout = DefaultTimeout
	}
	return &FS{timeout: timeout, stat: stat, lstat: lstat, pending: map[string]*call{}}
}

// Stat is os.Stat under the deadline.
func (b *FS) Stat(p string) (os.FileInfo, error) { return b.run("s:"+p, p, b.stat) }

// Lstat is os.Lstat under the deadline.
func (b *FS) Lstat(p string) (os.FileInfo, error) { return b.run("l:"+p, p, b.lstat) }

func (b *FS) busy(key string) bool {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.pending[key] != nil
}

func (b *FS) run(key, path string, fn StatFunc) (os.FileInfo, error) {
	b.mu.Lock()
	c := b.pending[key]
	if c == nil {
		c = &call{started: time.Now(), done: make(chan struct{})}
		b.pending[key] = c
		go b.do(key, path, fn, c)
	}
	b.mu.Unlock()
	left := b.timeout - time.Since(c.started)
	if left <= 0 {
		return nil, ErrTimeout // the in-flight stat is hung
	}
	t := time.NewTimer(left)
	defer t.Stop()
	select {
	case <-c.done:
		return c.fi, c.err
	case <-t.C:
		return nil, ErrTimeout
	}
}

func (b *FS) do(key, path string, fn StatFunc, c *call) {
	c.fi, c.err = fn(path)
	b.mu.Lock()
	delete(b.pending, key)
	b.mu.Unlock()
	close(c.done)
}

// Scoped bounds only the paths under its roots (the Drive mounts) through an
// FS; any other path gets the plain stat, unbounded: a slow but healthy disk
// (a spun-down HDD) must not read as missing.
type Scoped struct {
	fs    *FS
	plain StatFunc
	mu    sync.RWMutex
	roots []string
}

// DriveMounts bounds the stats under the publication seed paths (set by the
// seed reconciler) with Default; everything else uses os.Stat.
var DriveMounts = NewScoped(Default, os.Stat)

// NewScoped bounds paths under the roots with fs and stats others with plain.
func NewScoped(fs *FS, plain StatFunc) *Scoped { return &Scoped{fs: fs, plain: plain} }

// SetRoots replaces the bounded roots; empty and relative entries are ignored.
func (s *Scoped) SetRoots(roots []string) {
	clean := make([]string, 0, len(roots))
	for _, r := range roots {
		if filepath.IsAbs(r) {
			clean = append(clean, filepath.Clean(r))
		}
	}
	s.mu.Lock()
	s.roots = clean
	s.mu.Unlock()
}

// Stat is os.Stat, bounded when p is under a root.
func (s *Scoped) Stat(p string) (os.FileInfo, error) {
	if s.bounded(p) {
		return s.fs.Stat(p)
	}
	return s.plain(p)
}

// Holds reports whether p is a root or under one.
func (s *Scoped) Holds(p string) bool { return s.bounded(p) }

func (s *Scoped) bounded(p string) bool {
	p = filepath.Clean(p)
	s.mu.RLock()
	defer s.mu.RUnlock()
	for _, r := range s.roots {
		if p == r || strings.HasPrefix(p, r+string(filepath.Separator)) {
			return true
		}
	}
	return false
}

// Roots returns the bounded roots.
func (s *Scoped) Roots() []string {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return append([]string(nil), s.roots...)
}

var errPanicked = errors.New("the call panicked")

// Do runs fn, which may hang on a wedged mount, for at most limit; past it the
// answer is ErrTimeout and the ctx given to fn is canceled, for it to stop at the
// next step once the disk answers.
func Do[T any](limit time.Duration, fn func(ctx context.Context) (T, error)) (T, error) {
	type answer struct {
		v   T
		err error
	}
	ctx, cancel := context.WithTimeout(context.Background(), limit)
	defer cancel()
	done := make(chan answer, 1)
	go func() {
		a := answer{err: errPanicked}
		defer func() {
			if p := recover(); p != nil { // nobody else could: it would end the process
				a.err = fmt.Errorf("%w: %v", errPanicked, p)
			}
			done <- a
		}()
		a.v, a.err = fn(ctx)
	}()
	select {
	case a := <-done:
		return a.v, a.err
	case <-ctx.Done():
		var none T
		return none, ErrTimeout
	}
}
