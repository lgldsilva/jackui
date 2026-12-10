package atreststorage

import (
	"crypto/sha256"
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
	plain      []string // plaintext path per file, for the replace policy
	sizes      []int64
	index      segments.Index
	key        []byte
	completion storage.PieceCompletion
	replace    func(infoHash, plainAbs string) bool // nil: never replace a stale container
	// ckey is the info hash under which this adapter's verdicts are stored:
	// derived from the scope key, so the shared store never mixes them with a
	// plaintext storage's verdicts for the same torrent (or another scope's).
	ckey metainfo.Hash

	mu      sync.Mutex
	handles map[int]*fileHandle

	// present caches pieces whose containers were seen holding them, so the
	// on-disk probe runs once per piece per open, not on every Completion.
	presentMu sync.Mutex
	present   map[int]bool
}

// handle returns (opening on first use) the container for file index i, or
// ErrClosed once the torrent's storage is closed: the engine's hasher may still
// call in after Close, and must neither panic nor reopen a container.
func (t *torrent) handle(i int) (*fileHandle, error) {
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.handles == nil {
		return nil, ErrClosed
	}
	if h, ok := t.handles[i]; ok {
		return h, nil
	}
	h := &fileHandle{base: t.base, path: t.paths[i], size: t.sizes[i], key: t.key}
	if t.replace != nil {
		plain := t.plain[i]
		hash := t.hash.HexString()
		h.mayReplace = func() bool { return t.replace(hash, plain) }
	}
	t.handles[i] = h
	return h, nil
}

// piece builds the storage view anacrolix hands to the torrent engine.
func (t *torrent) piece(p metainfo.Piece) storage.PieceImpl {
	return &piece{t: t, index: p.Index(), off: p.Offset(), length: p.Length()}
}

// readAt reads plaintext from the torrent's concatenated stream.
func (t *torrent) readAt(p []byte, abs int64) (int, error) {
	var done int
	for i, e := range t.index.LocateIter(segments.Extent{Start: abs, Length: int64(len(p))}) {
		h, err := t.handle(i)
		if err != nil {
			return done, err
		}
		n, err := h.readAt(p[done:done+int(e.Length)], e.Start)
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
		h, err := t.handle(i)
		if err != nil {
			return done, err
		}
		n, err := h.writeAt(p[done:done+int(e.Length)], e.Start)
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

// setComplete records a piece's state in the shared completion store, under
// this scope's namespace.
func (t *torrent) setComplete(index int, complete bool) error {
	t.presentMu.Lock()
	if complete {
		t.present[index] = true
	} else {
		delete(t.present, index)
	}
	t.presentMu.Unlock()
	return t.completion.Set(metainfo.PieceKey{InfoHash: t.ckey, Index: index}, g.Some(complete))
}

// completionKey derives the store key for a torrent within a scope. The scope
// key goes in so two encrypted mounts holding the same torrent never trust
// each other's verdicts; SHA-256 keeps it one-way.
func completionKey(hash metainfo.Hash, scopeKey []byte) metainfo.Hash {
	h := sha256.New()
	h.Write([]byte("jackui-atrest-completion-v1\x00"))
	h.Write(scopeKey)
	h.Write(hash[:])
	var out metainfo.Hash
	copy(out[:], h.Sum(nil))
	return out
}

// piecePresent reports whether every file segment of [abs, abs+length) has
// its container on disk with sealed units at both ends of the segment. It is
// a presence check, not an integrity check (the piece hash is). It runs
// without the handles' locks, on fresh descriptors: anacrolix asks for
// completion under its client lock, which must not wait on a writer's fsync.
func (t *torrent) piecePresent(index int, abs, length int64) bool {
	t.presentMu.Lock()
	cached := t.present[index]
	t.presentMu.Unlock()
	if cached {
		return true
	}
	for i, e := range t.index.LocateIter(segments.Extent{Start: abs, Length: length}) {
		if e.Length == 0 {
			continue
		}
		if !probeSegment(t.base, t.paths[i], t.sizes[i], t.key, e.Start, e.Length) {
			return false
		}
	}
	t.presentMu.Lock()
	t.present[index] = true
	t.presentMu.Unlock()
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
		h, err := t.handle(i)
		if err != nil {
			return err
		}
		if err := h.ensureContainer(); err != nil {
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
		h, err := pc.t.handle(i)
		if err != nil {
			return err
		}
		if err := h.sealRange(e.Start, e.Length); err != nil {
			return err
		}
	}
	return pc.t.setComplete(pc.index, true)
}

// MarkNotComplete implements storage.PieceImpl.
func (pc *piece) MarkNotComplete() error { return pc.t.setComplete(pc.index, false) }

// Completion implements storage.PieceImpl. Verdicts live under a per-scope
// key (completionKey), so another storage's verdict for the same torrent is
// never read here. A "complete" verdict is still only trusted while the
// containers hold the piece: one deleted or replaced on the mount reads
// incomplete. anacrolix's file storage applies the same idea with a size check.
func (pc *piece) Completion() storage.Completion {
	c, err := pc.t.completion.Get(metainfo.PieceKey{InfoHash: pc.t.ckey, Index: pc.index})
	c.Err = errors.Join(c.Err, err)
	if c.Ok && c.Complete && c.Err == nil && !pc.t.piecePresent(pc.index, pc.off, pc.length) {
		c.Complete = false
	}
	return c
}
