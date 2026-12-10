package atreststorage

import (
	"errors"
	"io"
	"sync"

	g "github.com/anacrolix/generics"
	"github.com/anacrolix/torrent/metainfo"
	"github.com/anacrolix/torrent/segments"
	"github.com/anacrolix/torrent/storage"
)

// torrent holds one torrent's resolved layout and its lazily opened files.
type torrent struct {
	hash       metainfo.Hash
	base       string
	dir        string
	paths      []string
	sizes      []int64
	index      segments.Index
	key        []byte
	completion storage.PieceCompletion

	mu      sync.Mutex
	handles map[int]*fileHandle
}

// handle returns (opening on first use) the container for file index i.
func (t *torrent) handle(i int) *fileHandle {
	t.mu.Lock()
	defer t.mu.Unlock()
	if h, ok := t.handles[i]; ok {
		return h
	}
	h := &fileHandle{base: t.base, path: t.paths[i], size: t.sizes[i], key: t.key}
	t.handles[i] = h
	return h
}

// piece builds the storage view anacrolix hands to the torrent engine.
func (t *torrent) piece(p metainfo.Piece) storage.PieceImpl {
	return &piece{t: t, index: p.Index(), off: p.Offset(), length: p.Length()}
}

// readAt reads plaintext from the torrent's concatenated stream.
func (t *torrent) readAt(p []byte, abs int64) (int, error) {
	var done int
	for i, e := range t.index.LocateIter(segments.Extent{Start: abs, Length: int64(len(p))}) {
		n, err := t.handle(i).readAt(p[done:done+int(e.Length)], e.Start)
		done += n
		if int64(n) != e.Length {
			if err == nil {
				err = io.ErrUnexpectedEOF
			}
			return done, err
		}
	}
	return done, nil
}

// writeAt writes plaintext into the torrent's concatenated stream.
func (t *torrent) writeAt(p []byte, abs int64) (int, error) {
	var done int
	for i, e := range t.index.LocateIter(segments.Extent{Start: abs, Length: int64(len(p))}) {
		n, err := t.handle(i).writeAt(p[done:done+int(e.Length)], e.Start)
		done += n
		if int64(n) != e.Length {
			if err == nil {
				err = io.ErrShortWrite
			}
			return done, err
		}
	}
	return done, nil
}

// close releases every handle.
func (t *torrent) close() error {
	t.mu.Lock()
	defer t.mu.Unlock()
	var errs []error
	for _, h := range t.handles {
		errs = append(errs, h.close())
	}
	t.handles = nil
	return errors.Join(errs...)
}

// closeWriters flushes and releases only the write handles, so anacrolix can
// drop writers after completion while reads (seeding) continue.
func (t *torrent) closeWriters() error {
	t.mu.Lock()
	defer t.mu.Unlock()
	var errs []error
	for _, h := range t.handles {
		errs = append(errs, h.closeWriter())
	}
	return errors.Join(errs...)
}

// setComplete records a piece's state in the shared completion store.
func (t *torrent) setComplete(index int, complete bool) error {
	return t.completion.Set(metainfo.PieceKey{InfoHash: t.hash, Index: index}, g.Some(complete))
}

// present reports whether every file segment of [abs, abs+length) has its
// container on disk with sealed units at both ends of the segment. It is a
// presence check, not an integrity check: the piece hash (VerifyData) is.
func (t *torrent) present(abs, length int64) bool {
	for i, e := range t.index.LocateIter(segments.Extent{Start: abs, Length: length}) {
		if e.Length == 0 {
			continue
		}
		if !t.handle(i).unitsPresent(e.Start, e.Length) {
			return false
		}
	}
	return true
}

// ensureEmptyFiles creates the header-only container for every zero-length
// file, so the mount's listing matches the torrent even before any piece is
// written.
func (t *torrent) ensureEmptyFiles() error {
	for i, size := range t.sizes {
		if size != 0 {
			continue
		}
		if err := t.handle(i).ensureContainer(); err != nil {
			return err
		}
	}
	return nil
}

// piece is one piece's storage view. anacrolix passes PIECE-RELATIVE offsets to
// ReadAt/WriteAt (storage.Piece checks them against the piece length before
// forwarding); off/length translate them to the torrent's concatenated stream
// and anchor the completion range.
type piece struct {
	t      *torrent
	index  int
	off    int64
	length int64
}

// ReadAt implements storage.PieceImpl. off is relative to the piece.
func (pc *piece) ReadAt(p []byte, off int64) (int, error) {
	return pc.t.readAt(p, pc.off+off)
}

// WriteAt implements storage.PieceImpl. off is relative to the piece.
func (pc *piece) WriteAt(p []byte, off int64) (int, error) {
	return pc.t.writeAt(p, pc.off+off)
}

// MarkComplete seals and syncs every unit the piece covers, then records it as
// complete. It refuses to mark a piece whose bytes are not all present: that is
// the difference between a resumable download and silent corruption.
func (pc *piece) MarkComplete() error {
	for i, e := range pc.t.index.LocateIter(segments.Extent{Start: pc.off, Length: pc.length}) {
		if e.Length == 0 {
			continue
		}
		if err := pc.t.handle(i).sealRange(e.Start, e.Length); err != nil {
			return err
		}
	}
	return pc.t.setComplete(pc.index, true)
}

// MarkNotComplete implements storage.PieceImpl.
func (pc *piece) MarkNotComplete() error { return pc.t.setComplete(pc.index, false) }

// Completion implements storage.PieceImpl. A "complete" verdict from the
// shared store is only trusted when the containers still hold the piece: the
// store is keyed by info hash alone, so a verdict recorded by another storage
// (a plaintext download of the same torrent, or a container deleted from the
// mount) would otherwise mark pieces complete that were never written here.
// anacrolix's file storage applies the same idea with a size check.
func (pc *piece) Completion() storage.Completion {
	c, err := pc.t.completion.Get(metainfo.PieceKey{InfoHash: pc.t.hash, Index: pc.index})
	c.Err = errors.Join(c.Err, err)
	if c.Ok && c.Complete && c.Err == nil && !pc.t.present(pc.off, pc.length) {
		c.Complete = false
	}
	return c
}
