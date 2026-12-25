package publicationseed

import (
	"context"
	"slices"

	"github.com/anacrolix/torrent/metainfo"
)

// packShape is the length of each file of a torrent, by file index.
//
// A pack is whole when every file WITH CONTENT is there. A file of zero bytes
// is never published (it has no bytes to send), so it is not on the mount; it
// holds no byte of any piece either, so the torrent verifies and seeds without
// it (the streamer makes its own empty copy under DataDir).
type packShape []int64

// shapeOf is the shape of hash's cached metainfo, false when none is cached.
func (r *Reconciler) shapeOf(hash metainfo.Hash) (packShape, bool) {
	lengths, ok := r.Seeder.CachedFileLengths(hash)
	return packShape(lengths), ok
}

func (s packShape) has(idx int) bool { return idx >= 0 && idx < len(s) }

func (s packShape) empty(idx int) bool { return s[idx] == 0 }

// covered starts a pack's coverage by file index: the empty files need
// nobody to hold them.
func (s packShape) covered() []bool {
	covered := make([]bool, len(s))
	for i := range s {
		covered[i] = s.empty(i)
	}
	return covered
}

// whole reports whether group holds every file with content.
func (s packShape) whole(group []Candidate) bool {
	covered := s.covered()
	for _, c := range group {
		if _, idx, err := parseSource(c.SourcePath); err == nil && s.has(idx) {
			covered[idx] = true
		}
	}
	return allTrue(covered)
}

// withoutEmpty leaves the empty files' candidates out of group, each told so.
func (r *Reconciler) withoutEmpty(ctx context.Context, group []Candidate) []Candidate {
	hash, _, err := parseSource(group[0].SourcePath)
	if err != nil {
		return group
	}
	shape, ok := r.shapeOf(hash)
	if !ok {
		return group
	}
	content := group[:0:0]
	for _, c := range group {
		if _, idx, err := parseSource(c.SourcePath); err == nil && shape.has(idx) && shape.empty(idx) {
			r.setError(ctx, c.IntentID, c.SeedError, errEmptyFile.Error())
			continue
		}
		content = append(content, c)
	}
	return content
}

func allTrue(b []bool) bool { return !slices.Contains(b, false) }
