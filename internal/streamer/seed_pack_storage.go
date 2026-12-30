package streamer

import (
	"bytes"
	"context"
	"io"
	"os"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	g "github.com/anacrolix/generics"
	"github.com/anacrolix/torrent"
	"github.com/anacrolix/torrent/metainfo"
	"github.com/anacrolix/torrent/segments"
	"github.com/anacrolix/torrent/storage"
	"github.com/lgldsilva/jackui/internal/boundedfs"
)

// Bound validation across packs, including the probes of previous failures.
var packStatSlots = make(chan struct{}, 4)

type packRetry struct {
	file  int
	read  segments.Extent // failed block within file, empty for a stat failure
	delay time.Duration
	next  time.Time
}

func (r packRetry) failed(i int, now time.Time) packRetry {
	delay := min(time.Hour, max(2*time.Minute, 2*r.delay))
	return packRetry{file: i, read: r.read, delay: delay, next: now.Add(delay)}
}

func (s *Streamer) setPackRetry(ctx context.Context, seed *torrent.Torrent, retry packRetry) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if e := s.active[seed.InfoHash()]; e != nil && e.t == seed && ctx.Err() == nil {
		e.twinRetry = retry
	}
}

// Validate before entering the client. All owners use the same mount and
// layout, so one failed probe backs off this handle's entire pack.
func (s *Streamer) checkPack(ctx context.Context, seed *torrent.Torrent, files []metainfo.FileInfo, layout map[int]string) bool {
	s.mu.Lock()
	e := s.active[seed.InfoHash()]
	if e == nil || e.t != seed || ctx.Err() != nil {
		s.mu.Unlock()
		return false
	}
	retry := e.twinRetry
	s.mu.Unlock()
	valid := func(i int) bool {
		return files[i].Length == 0 || s.validPackFile(ctx, layout[i], files[i].Length)
	}
	failed := retry.file
	if retry.delay == 0 || valid(retry.file) {
		failed = scanPack(ctx, len(files), func(i int) bool {
			return retry.delay != 0 && i == retry.file || valid(i)
		})
	}
	if failed >= 0 {
		s.setPackRetry(ctx, seed, retry.failed(failed, time.Now()))
		return false
	}
	s.setPackRetry(ctx, seed, packRetry{})
	return ctx.Err() == nil
}

func (s *Streamer) validPackFile(ctx context.Context, path string, size int64) bool {
	ctx, cancel := context.WithTimeout(ctx, boundedfs.DefaultTimeout)
	defer cancel()
	select {
	case packStatSlots <- struct{}{}:
	case <-ctx.Done():
		return false
	}
	// Keep the slot until the syscall actually returns, even past the deadline.
	stat := os.Stat
	if s.mountFS != nil {
		stat = s.mountFS.Stat
	}
	done := make(chan bool, 1)
	go func() {
		defer func() { <-packStatSlots }()
		st, err := stat(path)
		done <- err == nil && st.Mode().IsRegular() && st.Size() == size
	}()
	select {
	case ok := <-done:
		return ok
	case <-ctx.Done():
		return false
	}
}

func scanPack(ctx context.Context, n int, valid func(int) bool) int {
	var next, bad atomic.Int64
	var wg sync.WaitGroup
	for range min(4, n) {
		wg.Go(func() {
			for ctx.Err() == nil && bad.Load() == 0 {
				i := int(next.Add(1) - 1)
				if i >= n {
					return
				}
				if !valid(i) {
					bad.CompareAndSwap(0, int64(i+1))
				}
			}
		})
	}
	wg.Wait()
	return int(bad.Load()) - 1
}

// Only for fully resolved, size-checked v1 layouts. Even OpenTorrent in the
// standard file backend probes links and creates empty files. Here neither
// OpenTorrent nor Completion touches the mount. Names in N are never paths.
type packStorage struct {
	ctx        context.Context
	cancel     context.CancelFunc
	failed     func()
	failure    atomic.Pointer[packRetry]
	open       func(string) (packFile, error)
	timeout    time.Duration
	layout     map[int]string
	completion *layoutCompletion
	index      segments.Index
	files      []metainfo.FileInfo
	read       atomic.Int64
}

func (s *Streamer) packStorage(info *metainfo.Info, hash metainfo.Hash, layout map[int]string) readOnlyClient {
	st := s.layoutClient(info, hash, layout)
	st.completion.seed = hash
	st.inner = &packStorage{
		open:    func(path string) (packFile, error) { return os.Open(path) },
		timeout: packReadTimeout, layout: layout, completion: st.completion,
		index: info.FileSegmentsIndex(), files: info.UpvertedFiles(),
	}
	return st
}

func (st *packStorage) OpenTorrent(_ context.Context, _ *metainfo.Info, hash metainfo.Hash) (storage.TorrentImpl, error) {
	return storage.TorrentImpl{Piece: func(p metainfo.Piece) storage.PieceImpl {
		return packPiece{st: st, p: p, key: metainfo.PieceKey{InfoHash: hash, Index: p.Index()}}
	}}, nil
}

type packPiece struct {
	st  *packStorage
	p   metainfo.Piece
	key metainfo.PieceKey
}

func (p packPiece) Completion() storage.Completion {
	c, err := p.st.completion.Get(p.key)
	if err != nil {
		return storage.Completion{Err: err}
	}
	return c
}

func (p packPiece) MarkComplete() error              { return p.st.completion.Set(p.key, g.Some(true)) }
func (p packPiece) MarkNotComplete() error           { return p.st.completion.Set(p.key, g.Some(false)) }
func (packPiece) WriteAt([]byte, int64) (int, error) { return 0, errRelocatedReadOnly }

type packFile interface {
	io.ReaderAt
	io.Closer
}

// A Drive read under load often takes longer than a stat, and a failed one
// closes the replacement. Stopping it never waits for this: closing cancels.
const packReadTimeout = 30 * time.Second
const packBlockSize = 64 << 10

// A wedged syscall keeps its slot even after the caller stops waiting. Keep
// peer reads independent of validation and bound them across all openings.
var packReadSlots = make(chan struct{}, 32)

func (p packPiece) ReadAt(b []byte, off int64) (int, error) {
	n, err := p.copyTo(bytes.NewBuffer(b[:0]), off, int64(len(b)))
	return int(n), err
}

func (p packPiece) WriteTo(w io.Writer) (int64, error) {
	return p.copyTo(w, 0, p.p.Length())
}

type packChunk struct {
	data []byte
	err  error
}

// Only the caller touches the peer's buffer or the hasher. Drop waits under
// the client lock for a hash to return, so cancel before dropping the twin.
func (p packPiece) copyTo(w io.Writer, off, size int64) (int64, error) {
	ctx, cancel := context.WithTimeout(p.st.ctx, p.st.timeout)
	defer cancel()
	chunks := make(chan packChunk)
	select {
	case packReadSlots <- struct{}{}:
		go p.readChunks(ctx, segments.Extent{Start: p.p.Offset() + off, Length: size}, chunks)
	case <-ctx.Done():
		return 0, ctx.Err() // no slot, no evidence against the file
	}
	var n int64
	readError := func(err error) error {
		return p.readError(err, segments.Extent{Start: p.p.Offset() + off + n, Length: min(size-n, packBlockSize)})
	}
	for n < size {
		var c packChunk
		var ok bool
		select {
		case <-ctx.Done():
			return n, readError(ctx.Err())
		case c, ok = <-chunks:
		}
		if !ok {
			return n, readError(io.ErrUnexpectedEOF)
		}
		if c.err != nil {
			return n, readError(c.err)
		}
		p.st.read.Add(int64(len(c.data)))
		count, err := w.Write(c.data)
		n += int64(count)
		if err != nil {
			return n, err
		}
		if count != len(c.data) {
			return n, io.ErrShortWrite
		}
	}
	return n, nil
}

func (p packPiece) readError(err error, remaining segments.Extent) error {
	if p.st.ctx.Err() == nil {
		for i, block := range p.st.index.LocateIter(remaining) {
			if block.Length > 0 {
				p.st.failure.CompareAndSwap(nil, &packRetry{file: i, read: block})
				break
			}
		}
		_ = p.MarkNotComplete()
		p.st.failed()
	}
	return err
}

func (p packPiece) readChunks(ctx context.Context, span segments.Extent, chunks chan<- packChunk) {
	defer func() { <-packReadSlots }()
	defer close(chunks)
	for i, e := range p.st.index.LocateIter(span) {
		if e.Length == 0 {
			continue
		}
		if ctx.Err() != nil {
			return
		}
		if err := p.st.readExtent(ctx, i, e, chunks); err != nil {
			select {
			case chunks <- packChunk{err: err}:
			case <-ctx.Done():
			}
			return
		}
	}
}

func (st *packStorage) readExtent(ctx context.Context, i int, e segments.Extent, chunks chan<- packChunk) error {
	var f packFile
	if !strings.ContainsRune(st.files[i].Attr, 'p') {
		var err error
		f, err = st.open(st.layout[i])
		if err != nil {
			return err
		}
		defer func() { _ = f.Close() }()
	}
	for e.Length > 0 && ctx.Err() == nil {
		b := make([]byte, min(e.Length, packBlockSize))
		if err := readPackBlock(f, b, e.Start); err != nil {
			return err
		}
		select {
		case chunks <- packChunk{data: b}:
		case <-ctx.Done():
			return ctx.Err()
		}
		e.Start += int64(len(b))
		e.Length -= int64(len(b))
	}
	return ctx.Err()
}

// Padding is already zeroed in the newly allocated block.
func readPackBlock(f packFile, b []byte, off int64) error {
	if f == nil {
		return nil
	}
	n, err := f.ReadAt(b, off)
	if err != nil && err != io.EOF {
		return err
	}
	if n != len(b) {
		return io.ErrUnexpectedEOF
	}
	return nil
}
