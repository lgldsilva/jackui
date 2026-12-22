package downloads

import (
	"context"
	"errors"
	"io"
	"io/fs"
	"log"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"github.com/lgldsilva/jackui/internal/boundedfs"
)

const (
	missingSweepEvery = 5 * time.Minute
	// missingSweepMax caps the rows checked per sweep and missingSweepBudget the
	// time it may take; the next sweep goes on where this one stopped.
	missingSweepMax    = 1000
	missingSweepBudget = time.Minute
)

// missingSweeper looks for completed downloads whose file left the disk. It
// only reads: rows, files and seeds are never touched, the verdicts go to marks.
type missingSweeper struct {
	list  func(context.Context) ([]completedPath, error)
	roots func() []string
	// fs bounds every access, so a hung FUSE mount cannot hold the sweep: Stat
	// is the file stat, Lstat is probeRoot (bounded the same way).
	fs     *boundedfs.FS
	marks  *missingFiles
	max    int
	budget time.Duration
	// Rotation cursors (last row id checked): rows already under suspicion are
	// re-checked first, in every sweep, then the rest of the table.
	suspectAt, healthyAt int
	// hung is the path whose stat timed out, per root. Until that stat answers
	// the root is left alone, or a wedged mount would park one more goroutine
	// in every sweep.
	hung map[string]string
}

func (w *Worker) newMissingSweeper() *missingSweeper {
	return &missingSweeper{
		list:   w.store.listCompletedPaths,
		roots:  w.storageRoots,
		fs:     boundedfs.NewWith(boundedfs.DefaultTimeout, os.Stat, probeRoot),
		marks:  &w.store.missing,
		max:    missingSweepMax,
		budget: missingSweepBudget,
		hung:   make(map[string]string),
	}
}

// startMissingSweep runs the sweep until Stop. The first one waits a whole
// interval: disks and mounts may still be coming up at boot.
func (w *Worker) startMissingSweep() {
	if w.store == nil {
		return
	}
	s := w.newMissingSweeper()
	w.doneWG.Add(1)
	go func() {
		defer w.doneWG.Done()
		t := time.NewTicker(missingSweepEvery)
		defer t.Stop()
		s.loop(w.readCtx(), t.C)
	}()
}

func (s *missingSweeper) loop(ctx context.Context, tick <-chan time.Time) {
	for {
		select {
		case <-ctx.Done():
			return
		case <-tick:
			s.sweep(ctx)
		}
	}
}

// storageRoots are the directories completed files may live under.
func (w *Worker) storageRoots() []string {
	roots := []string{w.dataDir, w.downloadDir, w.sharedDir}
	if w.extraRoots != nil {
		roots = append(roots, w.extraRoots()...)
	}
	return roots
}

func (s *missingSweeper) sweep(ctx context.Context) {
	rows, err := s.list(ctx)
	if err != nil {
		if ctx.Err() == nil {
			log.Printf("downloads: missing-files sweep list failed: %v", err)
		}
		return
	}
	suspects, healthy := s.marks.split(rows)
	p := newSweepPass(s.fs, s.roots(), s.hung)
	// Many suspects (a deleted library) must not starve the rest of the table.
	first := rotate(suspects, s.suspectAt, max(s.max/2, s.max-len(healthy)))
	second := rotate(healthy, s.healthyAt, s.max-len(first))
	s.check(ctx, p, first, &s.suspectAt)
	s.check(ctx, p, second, &s.healthyAt)
	if p.found > 0 {
		log.Printf("downloads: missing-files sweep: %d more completed download(s) without their file", p.found)
	}
}

// check judges rows in order, within half the sweep's budget, moving cursor to
// the last one judged.
func (s *missingSweeper) check(ctx context.Context, p *sweepPass, rows []completedPath, cursor *int) {
	deadline := time.Now().Add(s.budget / 2)
	for _, r := range rows {
		if ctx.Err() != nil || time.Now().After(deadline) {
			return
		}
		if s.marks.record(r, p.gone(r.path)) {
			p.found++
		}
		*cursor = r.id
	}
}

// rotate returns up to n rows (sorted by id) starting after id `after`,
// wrapping around at the end.
func rotate(rows []completedPath, after, n int) []completedPath {
	n = min(n, len(rows))
	if n <= 0 {
		return nil
	}
	start := sort.Search(len(rows), func(i int) bool { return rows[i].id > after })
	out := make([]completedPath, 0, n)
	for i := range n {
		out = append(out, rows[(start+i)%len(rows)])
	}
	return out
}

// sweepPass is one sweep's view of the storage roots, each probed once.
type sweepPass struct {
	fs    *boundedfs.FS
	roots []string
	up    map[string]bool
	hung  map[string]string // missingSweeper.hung
	found int               // files that became missing in this sweep
}

func newSweepPass(bfs *boundedfs.FS, roots []string, hung map[string]string) *sweepPass {
	p := &sweepPass{fs: bfs, up: make(map[string]bool), hung: hung}
	for _, r := range roots {
		if filepath.IsAbs(r) {
			p.roots = append(p.roots, filepath.Clean(r))
		}
	}
	return p
}

// gone reports a definite "this file does not exist" while its storage root is
// there. A path under no known root, an absent root, a timeout or any other
// error proves nothing.
func (p *sweepPass) gone(path string) bool {
	root := p.rootOf(path)
	if root == "" || !p.rootUp(root) {
		return false
	}
	// A completed file still in the piece cache may keep its .part name.
	return p.absent(root, path) && p.absent(root, path+partSuffix)
}

func (p *sweepPass) absent(root, path string) bool {
	_, err := p.fs.Stat(path)
	if errors.Is(err, boundedfs.ErrTimeout) {
		// Hung mount: every further file on it would wait the timeout again.
		p.up[root] = false
		p.hung[root] = path
	}
	return errors.Is(err, fs.ErrNotExist)
}

// rootOf is the deepest storage root holding path ("" for none).
func (p *sweepPass) rootOf(path string) string {
	best := ""
	for _, r := range p.roots {
		if len(r) > len(best) && strings.HasPrefix(path, strings.TrimSuffix(r, "/")+"/") {
			best = r
		}
	}
	return best
}

func (p *sweepPass) rootUp(root string) bool {
	up, known := p.up[root]
	if !known {
		up = p.recovered(root)
		if up {
			_, err := p.fs.Lstat(root)
			up = err == nil
		}
		p.up[root] = up
	}
	return up
}

// recovered reports whether the stat that once hung on root (if any) answers
// now. boundedfs fails at once while the old call is still stuck.
func (p *sweepPass) recovered(root string) bool {
	path, was := p.hung[root]
	if !was {
		return true
	}
	if _, err := p.fs.Stat(path); errors.Is(err, boundedfs.ErrTimeout) {
		return false
	}
	delete(p.hung, root)
	return true
}

// probeRoot fails unless p is a directory with something in it: the mount point
// of an unmounted disk is an empty directory.
func probeRoot(p string) (os.FileInfo, error) {
	f, err := os.Open(p)
	if err != nil {
		return nil, err
	}
	defer func() { _ = f.Close() }()
	if _, err := f.Readdirnames(1); err != nil {
		if errors.Is(err, io.EOF) {
			return nil, errors.New("storage root is empty")
		}
		return nil, err
	}
	return f.Stat()
}
