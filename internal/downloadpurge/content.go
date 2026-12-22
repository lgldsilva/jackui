package downloadpurge

import (
	"context"
	"errors"
	"os"
	"time"

	"github.com/lgldsilva/jackui/internal/boundedfs"
	"github.com/lgldsilva/jackui/internal/contentid"
)

const (
	samplePieces = 5           // per file: the first, the last and some in between
	sampleBytes  = 64 << 20    // per file, but never fewer than the first and the last
	totalBytes   = 1 << 30     // per removal; past it one piece per file is read
	readWait     = time.Minute // for one file on a mount
)

// pieces is what the metainfo says about the content of file i; false when it says
// nothing (a v2 torrent, or not one of its files).
func (m *torrentMeta) pieces(i int) (contentid.PieceSample, bool) {
	if m == nil || i < 0 || i >= len(m.files) || len(m.layout.Pieces) == 0 {
		return contentid.PieceSample{}, false
	}
	f := m.files[i]
	return contentid.PieceSample{PieceLen: m.layout.PieceLength, FileStart: f.Offset, FileLen: f.Length, Total: m.layout.Length, Hashes: m.layout.Pieces}, true
}

// checkable reports whether some piece lies wholly inside file i.
func (m *torrentMeta) checkable(i int) bool {
	s, ok := m.pieces(i)
	return ok && s.Count() > 0
}

// verify reads some of f and returns the file read, or why it is not known to be
// the torrent's: a name and a size are not enough to delete a file for good.
func (r *dataRefs) verify(f dataFile, root dataRoot, rel string) (os.FileInfo, error) {
	meta := r.metainfoOf(f.hash)
	if meta == nil {
		return nil, errNoMetainfo
	}
	limit := samplePieces
	if r.readBytes >= totalBytes {
		limit = 1
	}
	sample, known := meta.pieces(f.index)
	got, err := onDisk(r.roots, f.path, readWait, func(ctx context.Context) (reading, error) {
		return read(ctx, root, rel, sample, limit)
	})
	if err != nil {
		return nil, err
	}
	r.readBytes += got.bytes
	known = known && got.checked > 0
	proven := f.hash + "\x00" + f.home
	switch {
	case f.part && !f.recorded:
		// Its name is a guess: all of it must be there and match.
		if !known || got.info.Size() != f.size || got.matched < got.checked {
			return nil, errNotOurs
		}
	case f.part:
		if f.size >= 0 && got.info.Size() > f.size {
			return nil, errOtherFile
		}
		// Unfinished: what is missing yet does not match.
		r.proven[proven] = r.proven[proven] || got.matched > 0
	case !known && (f.home == "" || !r.proven[proven]):
		return nil, errUnverified
	case got.matched < got.checked:
		return nil, errDiffers
	case known:
		r.proven[proven] = true
	}
	return got.info, nil
}

type reading struct {
	info             os.FileInfo
	checked, matched int
	bytes            int64
}

func read(ctx context.Context, root dataRoot, rel string, sample contentid.PieceSample, limit int) (reading, error) {
	dir, err := os.OpenRoot(root.real)
	if err != nil {
		return reading{}, err
	}
	defer func() { _ = dir.Close() }()
	file, err := dir.Open(rel)
	if err != nil {
		return reading{}, err
	}
	defer func() { _ = file.Close() }()
	got := reading{}
	if got.info, err = file.Stat(); err != nil {
		return got, err
	}
	if !got.info.Mode().IsRegular() {
		return got, errThroughSymlink
	}
	got.checked, got.matched, got.bytes, err = sample.Check(ctx, file, limit, sampleBytes)
	if errors.Is(err, context.DeadlineExceeded) {
		err = boundedfs.ErrTimeout
	}
	return got, err
}
