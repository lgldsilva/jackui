package streamer

import (
	"context"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"time"

	"github.com/lgldsilva/jackui/internal/boundedfs"
)

// reservedTimeout bounds the whole search for what others keep in the cache: a
// path may be on a mount that hangs, and torrents may be waiting to open.
const reservedTimeout = 10 * time.Second

// reservedEntries tells which of these cache entries are, contain or are above
// one of paths, by name, through a link or a bind mount. One UNDER a path is not
// held: a mount that shows the whole cache folder must not turn expiry off. It fails when it cannot
// tell, except for a path that does not exist.
// onDrive are known by name only.
func reservedEntries(dataDir string, paths, onDrive, entries []string) (map[string]bool, error) {
	return boundedfs.Do(reservedTimeout, func(ctx context.Context) (map[string]bool, error) {
		r, err := newReservedSearch(ctx, dataDir, paths, onDrive)
		if err != nil {
			return nil, err
		}
		out := map[string]bool{}
		for _, name := range entries {
			if out[name], err = r.holds(ctx, name); err != nil {
				return nil, err
			}
		}
		return out, nil
	})
}

func newReservedSearch(ctx context.Context, dataDir string, paths, onDrive []string) (*reservedSearch, error) {
	r := &reservedSearch{seen: map[string]bool{}, same: map[uint64][]os.FileInfo{}, named: map[string]bool{}}
	r.roots = []string{filepath.Clean(dataDir)}
	if real, err := filepath.EvalSymlinks(dataDir); err != nil {
		return nil, err
	} else if real != r.roots[0] {
		r.roots = append(r.roots, real)
	}
	for _, p := range paths {
		if err := r.add(ctx, p); err != nil {
			return nil, err
		}
	}
	for _, p := range onDrive {
		r.named[entryOf(r.roots, p)] = true
	}
	return r, nil
}

// cacheKeeper tells whether an entry holds what others keep, whatever its name:
// asked before every deletion that does not go through the TTL. In doubt it
// fails, and nothing more may be deleted.
type cacheKeeper func(entry string) (bool, error)

// newCacheKeeper reads the finished downloads, the seeds and the configured
// folders once.
func (s *Streamer) newCacheKeeper() (cacheKeeper, error) {
	s.mu.Lock()
	holds, folders := s.ttl.holds, s.ttl.reserved
	s.mu.Unlock()
	ctx, cancel := context.WithTimeout(context.Background(), expiryReadTimeout)
	defer cancel()
	paths, onDrive, err := holds.loadPaths(ctx, false)
	if err != nil {
		return nil, err
	}
	if folders != nil {
		paths = append(paths, folders()...)
	}
	r, err := boundedfs.Do(reservedTimeout, func(ctx context.Context) (*reservedSearch, error) {
		return newReservedSearch(ctx, s.cfg.DataDir, paths, onDrive)
	})
	if err != nil {
		return nil, err
	}
	return func(entry string) (bool, error) {
		return boundedfs.Do(reservedTimeout, func(ctx context.Context) (bool, error) { return r.holds(ctx, entry) })
	}, nil
}

// missing: nothing can be at a path that goes through a file either.
func missing(err error) bool {
	return errors.Is(err, fs.ErrNotExist) || errors.Is(err, syscall.ENOTDIR)
}

type reservedSearch struct {
	roots []string // the cache folder, as configured and as it really is
	named map[string]bool
	seen  map[string]bool
	// same are the paths and everything above them, by inode, to recognise one
	// that has another name in the cache.
	same map[uint64][]os.FileInfo
}

func (r *reservedSearch) add(ctx context.Context, p string) error {
	if p == "" {
		return nil
	}
	real, err := filepath.EvalSymlinks(p)
	if err != nil && !missing(err) {
		return err
	}
	for _, p := range []string{p, real} {
		if p == "" {
			continue
		}
		r.named[entryOf(r.roots, p)] = true
		if err := r.addChain(filepath.Clean(p)); err != nil {
			return err
		}
	}
	return ctx.Err()
}

func (r *reservedSearch) addChain(p string) error {
	for ; !r.seen[p]; p = filepath.Dir(p) {
		r.seen[p] = true
		fi, err := os.Stat(p)
		if missing(err) {
			continue
		}
		if err != nil {
			return err
		}
		r.same[inodeOf(fi)] = append(r.same[inodeOf(fi)], fi)
	}
	return nil
}

func (r *reservedSearch) known(fi os.FileInfo) bool {
	for _, other := range r.same[inodeOf(fi)] {
		if os.SameFile(fi, other) {
			return true
		}
	}
	return false
}

func (r *reservedSearch) holds(ctx context.Context, entry string) (bool, error) {
	if r.named[entry] {
		return true, nil
	}
	return r.leadsThere(ctx, filepath.Join(r.roots[0], entry))
}

// leadsThere looks at the entry and at everything in it: a single file may be
// mounted elsewhere too.
func (r *reservedSearch) leadsThere(ctx context.Context, entry string) (bool, error) {
	fi, err := os.Stat(entry)
	if err != nil || r.known(fi) {
		return true, nil // gone or a broken link: not ours to expire now
	}
	found := false
	err = filepath.WalkDir(entry, func(_ string, d fs.DirEntry, err error) error {
		if err == nil {
			err = ctx.Err()
		}
		if err != nil {
			return err
		}
		fi, err := d.Info()
		if err != nil {
			return err
		}
		if r.known(fi) {
			found = true
			return fs.SkipAll
		}
		return nil
	})
	return found, err
}

// entryOf is the cache entry that is path or contains it, "" when none does.
func entryOf(roots []string, path string) string {
	path = filepath.Clean(path)
	for _, root := range roots {
		if rel, ok := strings.CutPrefix(path, strings.TrimSuffix(root, string(filepath.Separator))+string(filepath.Separator)); ok {
			name, _, _ := strings.Cut(rel, string(filepath.Separator))
			return name
		}
	}
	return ""
}
