package downloadpurge

import (
	"context"
	"errors"
	"io"
	"os"
	"path/filepath"
	"time"

	"github.com/lgldsilva/jackui/internal/boundedfs"
	"github.com/lgldsilva/jackui/internal/contentid"
	"github.com/lgldsilva/jackui/internal/downloads"
)

const (
	samplePieces = 5           // per file: the first, the last and some in between
	sampleBytes  = 64 << 20    // per file, but never fewer than the first and the last
	totalBytes   = 1 << 30     // per removal; past it only the first and the last are read
	readWait     = time.Minute // for one file on a mount
)

// sample is what to read of a file, and how to judge it.
type sample struct {
	pieces []int64
	shared bool // they reach into other files: this one has no whole piece to itself
	all    bool // every one must match; otherwise one, and none that differs
}

// sampleOf chooses the pieces that can prove f, which has size bytes now; none when
// nothing can. An unfinished file answers for the pieces the engine recorded as
// verified, and without a record it must be all there.
func (r *dataRefs) sampleOf(meta *torrentMeta, f dataFile, size int64) sample {
	pieces := meta.pieceMap()
	first, end := pieces.Inside(f.index)
	inside := numbers(first, end)
	touching := numbers(pieces.Touching(f.index))
	if f.part && f.index >= 0 {
		done := r.records[f.hash]
		if got := recorded(inside, done); len(got) > 0 {
			return sample{pieces: got}
		}
		if got := recorded(touching, done); len(got) > 0 {
			return sample{pieces: got, shared: true}
		}
		if size != f.size {
			return sample{}
		}
	}
	if len(inside) > 0 {
		return sample{pieces: inside, all: true}
	}
	return sample{pieces: touching, shared: true, all: true}
}

// verify reads some of f and returns the file read, or why it is not known to be
// the torrent's: a name and a size are not enough to delete a file for good.
func (r *dataRefs) verify(f dataFile, root dataRoot, rel string) (os.FileInfo, error) {
	meta := r.metainfoOf(f.hash)
	if meta == nil {
		return nil, errNoMetainfo
	}
	if f.index >= 0 && f.index < len(meta.files) && meta.files[f.index].Pad {
		return nil, errNotOurs
	}
	info, err := r.prove(meta, f, reader{root: root, rel: rel, f: f, meta: meta, dataDir: filepath.Clean(r.p.dataDir)})
	if (errors.Is(err, errUnverified) || errors.Is(err, errDiffers) || errors.Is(err, errOtherFile)) && f.part && !f.recorded {
		return nil, errNotOurs // its name was a guess
	}
	return info, err
}

func (r *dataRefs) prove(meta *torrentMeta, f dataFile, from reader) (os.FileInfo, error) {
	got, err := onDisk(r.roots, f.path, readWait, from.stat)
	if err != nil {
		return nil, err
	}
	if f.size >= 0 && got.Size() > f.size {
		return nil, errOtherFile
	}
	home := f.hash + "\x00" + f.home
	if f.size == 0 {
		if f.home == "" || !r.proven[home] {
			return nil, errUnverified
		}
		return got, nil
	}
	want := r.sampleOf(meta, f, got.Size())
	want.pieces = contentid.Spread(want.pieces, r.pieceLimit(meta))
	if len(want.pieces) == 0 {
		return nil, errUnverified
	}
	if want.shared {
		from.known = r.sharedPieces(home, want.pieces)
	}
	res, err := onDisk(r.roots, f.path, readWait, func(ctx context.Context) (reading, error) { return from.read(ctx, want) })
	if err != nil {
		return nil, err
	}
	r.readBytes += res.bytes
	for piece, p := range res.shared {
		r.shared[sharedKey{home, piece}] = p
	}
	switch {
	case !unchanged(got, res.info):
		return nil, errReplaced
	case want.shared && (res.differ > 0 || res.matched == 0 || (want.all && res.matched < len(want.pieces))):
		return nil, errUnverified // it may be this file or the one next to it
	case res.differ > 0 || res.matched == 0:
		return nil, errDiffers
	}
	r.proven[home] = true
	return res.info, nil
}

func (r *dataRefs) pieceLimit(meta *torrentMeta) int {
	if r.readBytes >= totalBytes {
		return 2
	}
	return int(min(samplePieces, max(2, sampleBytes/max(1, meta.layout.PieceLength))))
}

// numbers returns first <= n < end.
func numbers(first, end int64) []int64 {
	if first >= end {
		return nil
	}
	out := make([]int64, end-first)
	for i := range out {
		out[i] = first + int64(i)
	}
	return out
}

func recorded(pieces []int64, done []bool) (out []int64) {
	for _, p := range pieces {
		if p < int64(len(done)) && done[p] {
			out = append(out, p)
		}
	}
	return out
}

// pieceMap is empty when the metainfo says nothing about content (a v2 torrent).
func (m *torrentMeta) pieceMap() contentid.PieceMap {
	if m.spans == nil {
		for _, f := range m.files {
			m.spans = append(m.spans, contentid.Span{Start: f.Offset, Len: f.Length, Pad: f.Pad})
		}
	}
	return contentid.PieceMap{PieceLen: m.layout.PieceLength, Total: m.layout.Length, Hashes: m.layout.Pieces, Files: m.spans}
}

// sharedPiece is a piece read across files, for the next small file in it. It holds
// for a file only when that one was among those read, and is still the same.
type sharedPiece struct {
	matched bool
	used    map[int]usedFile // by index in the torrent
}

type usedFile struct {
	path string
	info os.FileInfo
}

type sharedKey struct {
	home  string // torrent and folder
	piece int64
}

func (r *dataRefs) sharedPieces(home string, pieces []int64) map[int64]sharedPiece {
	out := map[int64]sharedPiece{}
	for _, piece := range pieces {
		if p, ok := r.shared[sharedKey{home, piece}]; ok {
			out[piece] = p
		}
	}
	return out
}

// reader reads f and, for the pieces it shares, the torrent's files next to it. It
// may outlive the wait for it, so it changes nothing but its own.
type reader struct {
	root    dataRoot
	rel     string
	f       dataFile
	meta    *torrentMeta
	dataDir string
	known   map[int64]sharedPiece
}

type reading struct {
	info            os.FileInfo
	matched, differ int
	bytes           int64
	shared          map[int64]sharedPiece
}

func (r reader) stat(context.Context) (os.FileInfo, error) {
	root, err := os.OpenRoot(r.root.real)
	if err != nil {
		return nil, err
	}
	defer func() { _ = root.Close() }()
	return root.Lstat(r.rel)
}

func (r reader) read(ctx context.Context, want sample) (got reading, err error) {
	root, err := os.OpenRoot(r.root.real)
	if err != nil {
		return got, err
	}
	defer func() { _ = root.Close() }()
	files := &openFiles{root: root, open: map[int]*os.File{}, used: map[int]usedFile{}}
	defer files.close()
	if err := files.add(r.f.index, r.rel, r.f.path, 0); err != nil {
		return got, err
	}
	got.info, got.shared = files.used[r.f.index].info, map[int64]sharedPiece{}
	pieces := r.meta.pieceMap()
	for _, piece := range want.pieces {
		matched, n, err := false, int64(0), error(nil)
		if p, ok := r.known[piece]; ok && p.holds(r.f, got.info) {
			matched = p.matched
		} else {
			matched, n, err = pieces.Check(ctx, piece, func(i int, size int64) (io.ReaderAt, error) { return r.neighbour(files, i, size) })
		}
		got.bytes += n
		switch {
		case errors.Is(err, context.DeadlineExceeded):
			return got, boundedfs.ErrTimeout
		case want.shared && err != nil:
			continue // not all of it is there to be read
		case err != nil && !errors.Is(err, contentid.ErrShort):
			return got, err
		case matched:
			got.matched++
		default:
			got.differ++
		}
		if want.shared {
			got.shared[piece] = sharedPiece{matched, files.used}
		}
	}
	return got, nil
}

func (p sharedPiece) holds(f dataFile, info os.FileInfo) bool {
	used, ok := p.used[f.index]
	return ok && used.path == f.path && unchanged(used.info, info)
}

// neighbour opens file i of the torrent where f's own folder has it.
func (r reader) neighbour(files *openFiles, i int, size int64) (io.ReaderAt, error) {
	if file, ok := files.open[i]; ok {
		return file, nil
	}
	var paths []string
	switch {
	case r.f.cached:
		paths = []string{filepath.Join(r.dataDir, r.meta.files[i].Path)}
	case r.f.home != "":
		paths = r.meta.pathsIn(r.f.home, i)
	}
	for _, path := range paths {
		for _, path := range []string{path, path + partSuffix} {
			rel, err := filepath.Rel(r.root.path, path)
			if err != nil || !filepath.IsLocal(rel) {
				continue
			}
			if files.add(i, rel, path, size) == nil {
				return files.open[i], nil
			}
		}
	}
	return nil, os.ErrNotExist
}

// openFiles are files of one torrent, by index.
type openFiles struct {
	root *os.Root
	open map[int]*os.File
	used map[int]usedFile
}

// add opens a regular file that has at least size bytes.
func (o *openFiles) add(i int, rel, path string, size int64) error {
	if info, err := o.root.Lstat(rel); err != nil {
		return err
	} else if !info.Mode().IsRegular() { // opening a pipe would wait for its other end
		return errThroughSymlink
	}
	file, err := o.root.Open(rel)
	if err != nil {
		return err
	}
	info, err := file.Stat()
	if err == nil && (!info.Mode().IsRegular() || info.Size() < size) {
		err = contentid.ErrShort
	}
	if err != nil {
		_ = file.Close()
		return err
	}
	o.open[i], o.used[i] = file, usedFile{path, info}
	return nil
}

func (o *openFiles) close() {
	for _, f := range o.open {
		_ = f.Close()
	}
}

// readRecords keeps what the engine verified of each torrent, before they stop: a
// torrent in the cache takes that knowledge with it.
func (r *dataRefs) readRecords(rows []downloads.Download) {
	for _, d := range rows {
		meta := r.metainfo(d)
		if meta == nil || r.records[meta.hash] != nil {
			continue
		}
		if hash, err := hashOf(d); err == nil {
			r.records[meta.hash] = r.p.streamer.CompletedPieces(hash, len(meta.layout.Pieces)/20)
		}
	}
}
