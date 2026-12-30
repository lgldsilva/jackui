package streamer

import (
	"errors"
	"io"
	"path/filepath"
	"strings"
	"sync"

	"github.com/anacrolix/torrent"
	"github.com/anacrolix/torrent/metainfo"
	"github.com/anacrolix/torrent/storage"
)

// ErrFileIncomplete: the torrent is active here but this file is not whole.
var ErrFileIncomplete = errors.New("file is not complete")

// ErrSourceUnknown: nothing recorded where the handle reads from. It is
// treated as a file this node does not have.
var ErrSourceUnknown = errors.New("torrent source unknown")

// CompleteFile is a whole file of an active torrent. Reading it never asks the
// swarm for anything: a piece that stops being complete fails the read.
type CompleteFile struct {
	io.ReadSeeker
	Name string // path inside the torrent
	Size int64
	// Path is the file read, "" when it is in the piece cache. A path belongs
	// to whoever downloaded there: check it before handing the file out.
	Path string

	release func()
}

// Close must be called once the file is no longer read: it releases the reader
// held across pauses without ever advertising a hidden piece.
func (c *CompleteFile) Close() error {
	c.release()
	return nil
}

// handleSource is where a client handle reads its files from. path is nil for
// the piece cache.
type handleSource struct {
	t    *torrent.Torrent
	path func(info *metainfo.Info, index int) string
	// layout is the finished files it reads, nil unless it is relocated.
	layout map[int]string
	// root is where it writes them, nil unless that is a download's destination.
	root *rootedStorage
}

type handleSources struct {
	mu     sync.Mutex
	byHash map[metainfo.Hash]handleSource
}

func (h *handleSources) set(t *torrent.Torrent, st storage.ClientImpl) {
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.byHash == nil {
		h.byHash = map[metainfo.Hash]handleSource{}
	}
	h.byHash[t.InfoHash()] = handleSource{t: t, path: sourcePathOf(st), layout: layoutOf(st), root: rootOf(st)}
}

func (h *handleSources) get(t *torrent.Torrent) (handleSource, bool) {
	h.mu.Lock()
	defer h.mu.Unlock()
	src, ok := h.byHash[t.InfoHash()]
	return src, ok && src.t == t
}

func (h *handleSources) forget(hash metainfo.Hash) {
	h.mu.Lock()
	defer h.mu.Unlock()
	delete(h.byHash, hash)
}

// dropOrphan drops a handle that never became active, which no reaper would
// clean up after. A newer handle of the same torrent keeps its source.
func (s *Streamer) dropOrphan(t *torrent.Torrent) {
	t.Drop()
	h := &s.sources
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.byHash[t.InfoHash()].t == t {
		delete(h.byHash, t.InfoHash())
	}
}

// sourcePathOf mirrors the path makers of the storages built in this package.
func sourcePathOf(st storage.ClientImpl) func(*metainfo.Info, int) string {
	switch r := st.(type) {
	case rootedStorage:
		return func(info *metainfo.Info, index int) string {
			files := info.UpvertedFiles()
			rel := downloadFileRelPath(storage.FilePathMakerOpts{Info: info, File: &files[index]})
			return filepath.Join(downloadTorrentDir(r.dir, info.BestName(), r.sanitize), rel)
		}
	case readOnlyClient:
		// A file missing from the layout is read from the piece cache.
		return func(_ *metainfo.Info, index int) string { return r.layout[index] }
	}
	return nil
}

// CompleteFile opens a file of an active torrent that is entirely on disk:
// ErrTorrentNotActive, ErrFileIncomplete or another error otherwise. The caller
// closes it.
func (s *Streamer) CompleteFile(hash metainfo.Hash, index int) (*CompleteFile, error) {
	return s.CompleteFileFor(hash, index, nil)
}

// CompleteFileFor checks the exact path of the captured handle before probing
// its storage or holding any pieces. Cache files have no owner to check.
func (s *Streamer) CompleteFileFor(hash metainfo.Hash, index int, authorize func(string) error) (*CompleteFile, error) {
	t := s.activeHandle(hash)
	if t == nil || t.Info() == nil {
		return nil, ErrTorrentNotActive
	}
	files := t.Files()
	if index < 0 || index >= len(files) {
		return nil, ErrTorrentNotActive
	}
	src, ok := s.sources.get(t)
	if !ok {
		return nil, ErrSourceUnknown
	}
	var path string
	if src.path != nil {
		path = src.path(t.Info(), index)
	}
	if path != "" && authorize != nil {
		if err := authorize(path); err != nil {
			return nil, err
		}
	}
	f := files[index]
	for i, piece := range f.State() {
		if !piece.Complete && !hiddenComplete(t, f.BeginPieceIndex()+i) {
			return nil, ErrFileIncomplete
		}
	}
	out := &CompleteFile{Name: f.Path(), Path: path, Size: f.Length(), release: s.seedGateOf(t).holdExport(spanOf(f)),
		ReadSeeker: io.NewSectionReader(completeFileAt{t: t, start: f.Offset(), track: &trackingReader{streamer: s, hash: hash}}, 0, f.Length())}
	return out, nil
}

// Consult the storage verdict directly. Offering or hashing a piece here
// would share it even when another piece turns out to be missing.
func hiddenComplete(t *torrent.Torrent, index int) bool {
	p, ok := t.Piece(index).Storage().PieceImpl.(gatedPiece)
	if !ok || p.gate.offers(index) {
		return false
	}
	c := p.stored.Completion()
	return c.Ok && c.Complete && c.Err == nil
}

func (g *seedGate) holdExport(span pieceSpan) func() {
	if g == nil {
		return func() {}
	}
	g.mu.Lock()
	g.open[span]++
	g.mu.Unlock()
	return sync.OnceFunc(func() { g.release(span, false) })
}

// completeFileAt reads a file's bytes straight from the torrent's storage.
type completeFileAt struct {
	t     *torrent.Torrent
	start int64
	track *trackingReader
}

func (r completeFileAt) ReadAt(p []byte, off int64) (int, error) {
	r.track.bumpAccess()
	read := 0
	for read < len(p) {
		n, err := r.readPiece(p[read:], r.start+off+int64(read))
		read += n
		if err != nil {
			return read, err
		}
	}
	return read, nil
}

// readPiece reads at a torrent offset, up to the end of its piece.
func (r completeFileAt) readPiece(p []byte, at int64) (int, error) {
	select {
	case <-r.t.Closed():
		return 0, ErrTorrentNotActive
	default:
	}
	length := r.t.Info().PieceLength
	index := int(at / length)
	if index >= r.t.NumPieces() {
		return 0, io.ErrUnexpectedEOF
	}
	if !r.t.PieceState(index).Complete && !hiddenComplete(r.t, index) {
		return 0, ErrFileIncomplete
	}
	within := at % length
	if left := length - within; int64(len(p)) > left {
		p = p[:left]
	}
	n, err := r.t.Piece(index).Storage().ReadAt(p, within)
	if n > 0 {
		return n, nil
	}
	if err == nil || errors.Is(err, io.EOF) {
		err = io.ErrUnexpectedEOF
	}
	return 0, err
}

// CachedFiles lists the files of a torrent from its cached metadata, without
// activating it. Padding files are left out: they are never kept on disk.
func (s *Streamer) CachedFiles(hash metainfo.Hash) []FileInfo {
	if s == nil {
		return nil
	}
	mi := s.loadCachedMetainfo(hash)
	if mi == nil {
		return s.filesFromMetadataCache(hash)
	}
	info, err := mi.UnmarshalInfo()
	if err != nil {
		return s.filesFromMetadataCache(hash)
	}
	return PreviewFiles(&info)
}

// PreviewFiles returns the same indexes as CachedFiles for parsed torrent metadata.
func PreviewFiles(info *metainfo.Info) []FileInfo {
	files := info.UpvertedFiles()
	paths := infoRelPaths(info, files)
	out := make([]FileInfo, 0, len(files))
	for i, f := range files {
		if !isPadding(info.BestName(), paths[i]) {
			out = append(out, FileInfo{Index: i, Path: paths[i], Size: f.Length, IsVideo: videoExtensions[strings.ToLower(filepath.Ext(paths[i]))]})
		}
	}
	return out
}

func (s *Streamer) filesFromMetadataCache(hash metainfo.Hash) []FileInfo {
	ctx, cancel := dbCtx()
	defer cancel()
	cm := s.cache.Get(ctx, hash.HexString())
	if cm == nil {
		return nil
	}
	out := make([]FileInfo, 0, len(cm.Files))
	for _, f := range cm.Files {
		if !isPadding(cm.Name, f.Path) {
			out = append(out, FileInfo{Index: f.Index, Path: f.Path, Size: f.Size, IsVideo: f.IsVideo})
		}
	}
	return out
}

// isPadding recognises BEP 47 padding by its ".pad/" folder.
func isPadding(name, path string) bool {
	return strings.HasPrefix(strings.TrimPrefix(path, name+"/"), ".pad/")
}
