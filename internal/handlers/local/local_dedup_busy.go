package local

import (
	"context"
	"path/filepath"
	"time"

	"github.com/lgldsilva/jackui/internal/boundedfs"
)

// dedupLookup bounds the search for unfinished downloads: one of them may be on
// a mount that hangs, and it runs while other cleanups wait.
const dedupLookup = 10 * time.Second

// busy refuses files that an unfinished download owns. Two of them can be equal
// just because both are still empty, and the bytes of either may yet change.
func (d dedupDeleter) busy(ctx context.Context, files ...string) string {
	if d.purge.dls == nil {
		return ""
	}
	writing, err := d.purge.dls.UnfinishedPaths(ctx)
	if err != nil {
		return refusedFailed
	}
	held, err := boundedfs.Do(dedupLookup, func(ctx context.Context) (bool, error) {
		return holdsAny(ctx, writing, files)
	})
	if err != nil {
		return refusedFailed
	}
	if held {
		return refusedDownload
	}
	return ""
}

func holdsAny(ctx context.Context, owners, files []string) (bool, error) {
	names := make([]string, 0, 2*len(files))
	for _, f := range files {
		names = append(names, f, realPath(f)) // reached through a symlinked folder
	}
	for _, owner := range owners {
		if ctx.Err() != nil {
			return false, ctx.Err()
		}
		real := realPath(owner)
		for _, name := range names {
			if holdsPath(owner, name) || holdsPath(real, name) {
				return true, nil
			}
		}
	}
	return false, nil
}

func holdsPath(owner, abs string) bool { return owner == abs || withinBase(owner, abs) }

func realPath(p string) string {
	if real, err := filepath.EvalSymlinks(p); err == nil {
		return real
	}
	return p
}
