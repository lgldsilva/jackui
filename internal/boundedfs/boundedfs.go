// Package boundedfs runs filesystem stats with a deadline. Paths on a FUSE
// mount (the rclone Drive mount) can hang a stat indefinitely when the mount
// wedges; callers on hot paths (torrent activation, stream resolution, the
// Drive seed reconciler) must not hang with it.
package boundedfs

import (
	"errors"
	"os"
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

// FS runs stats under a deadline with at most one in flight per path: a path
// whose last stat still hangs answers ErrTimeout at once, so a wedged mount
// costs one parked goroutine per path, not one per call.
type FS struct {
	timeout     time.Duration
	stat, lstat StatFunc
	mu          sync.Mutex
	pending     map[string]bool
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
	return &FS{timeout: timeout, stat: stat, lstat: lstat, pending: map[string]bool{}}
}

// Stat is os.Stat under the deadline.
func (b *FS) Stat(p string) (os.FileInfo, error) { return b.run("s:"+p, p, b.stat) }

// Lstat is os.Lstat under the deadline.
func (b *FS) Lstat(p string) (os.FileInfo, error) { return b.run("l:"+p, p, b.lstat) }

func (b *FS) busy(key string) bool {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.pending[key]
}

func (b *FS) run(key, path string, fn StatFunc) (os.FileInfo, error) {
	b.mu.Lock()
	if b.pending[key] {
		b.mu.Unlock()
		return nil, ErrTimeout
	}
	b.pending[key] = true
	b.mu.Unlock()
	type result struct {
		fi  os.FileInfo
		err error
	}
	ch := make(chan result, 1)
	go func() {
		fi, err := fn(path)
		b.mu.Lock()
		delete(b.pending, key)
		b.mu.Unlock()
		ch <- result{fi, err}
	}()
	t := time.NewTimer(b.timeout)
	defer t.Stop()
	select {
	case r := <-ch:
		return r.fi, r.err
	case <-t.C:
		return nil, ErrTimeout
	}
}
