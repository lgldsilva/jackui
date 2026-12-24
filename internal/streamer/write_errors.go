package streamer

import (
	"errors"
	"log"
	"sync"
	"syscall"
	"time"

	"github.com/anacrolix/torrent"
	"github.com/anacrolix/torrent/metainfo"
	"github.com/anacrolix/torrent/storage"

	"github.com/lgldsilva/jackui/internal/diskutil"
)

// anacrolix disables data download for good on the first failed chunk write
// and only logs it. The streamer owns that decision instead: the FIRST error of
// a handle stops its data download and is reported once, and the download is
// re-enabled by RetryWrites (a resumed download) or by the gc tick
// (retryFaultedWrites: a stream nobody resumes).

const (
	// writeRetryMin/Max bound the wait between automatic retries.
	writeRetryMin = time.Minute
	writeRetryMax = 30 * time.Minute
	// writeRetryFree is the free space a full disk must show before an
	// automatic retry: less would only fail again.
	writeRetryFree = 256 << 20
)

// WriteFault is a torrent whose chunk could not be written to Dir (empty when
// its files live in several places). Torrent is the handle that failed: by the
// time the handler runs, Hash may be served by a newer one.
type WriteFault struct {
	Torrent *torrent.Torrent
	Hash    metainfo.Hash
	Name    string
	Dir     string
	Err     error
	// ReadOnly: refused by design, the piece overlaps a completed file that is
	// only read where it was moved to.
	ReadOnly bool
}

// writeFaultState is one handle's fault. stopped=false means a retry is under
// way: the record is kept so that a new failure waits longer than the last.
type writeFaultState struct {
	t       *torrent.Torrent
	dir     string
	err     error
	stopped bool
	since   time.Time // when it stopped, or when it was last retried
	wait    time.Duration
}

// writeFaults is the fault bookkeeping. mu is held across the engine calls so
// a stop and a retry can never interleave into "disabled, but not recorded".
// Lock order: mu before the client lock; never taken with Streamer.mu held.
type writeFaults struct {
	mu      sync.Mutex
	byHash  map[metainfo.Hash]*writeFaultState
	handler func(WriteFault)
	free    func(string) (int64, bool) // test seam; nil = diskutil.BoundedUsage
}

// SetWriteErrorHandler registers the callback told once per write fault. It
// runs on its own goroutine, after the torrent stopped downloading.
func (s *Streamer) SetWriteErrorHandler(fn func(WriteFault)) {
	s.faults.mu.Lock()
	defer s.faults.mu.Unlock()
	s.faults.handler = fn
}

// rootedStorage remembers the directory a per-torrent storage writes under.
type rootedStorage struct {
	storage.ClientImpl
	dir      string
	sanitize func(string) string
}

// watchWrites installs the write-error callback on a handle just created. The
// handle keeps it, and its storage, across every later re-add.
func (s *Streamer) watchWrites(t *torrent.Torrent, st storage.ClientImpl) {
	s.sources.set(t, st)
	dir := writeDirOf(st, s.cfg.DataDir)
	t.SetOnWriteChunkError(func(err error) { s.onWriteError(t, dir, err) })
}

func writeDirOf(st storage.ClientImpl, dataDir string) string {
	switch r := st.(type) {
	case rootedStorage:
		return r.dir
	case readOnlyClient:
		return "" // one path per file
	}
	return dataDir
}

// onWriteError stops t and reports the fault. Chunks already in flight fail
// too, each with its own call: only the first one does anything. One that
// arrives after a retry stops the torrent again: the error does not say when
// its write began, and a needless stop is recoverable, a missed one is not. A
// write that outlived its handle (Drop closes the storage under it) says nothing
// about the handle that replaced it, and is ignored.
func (s *Streamer) onWriteError(t *torrent.Torrent, dir string, err error) {
	h := t.InfoHash()
	f := &s.faults
	f.mu.Lock()
	if live, ok := s.client.Torrent(h); !ok || live != t {
		f.mu.Unlock()
		return
	}
	cur := f.byHash[h]
	if cur != nil && cur.t == t && cur.stopped {
		f.mu.Unlock()
		return
	}
	wait := writeRetryMin
	if cur != nil && cur.t == t {
		wait = min(cur.wait*2, writeRetryMax)
	}
	if f.byHash == nil {
		f.byHash = map[metainfo.Hash]*writeFaultState{}
	}
	f.byHash[h] = &writeFaultState{t: t, dir: dir, err: err, stopped: true, since: time.Now(), wait: wait}
	t.DisallowDataDownload()
	handler := f.handler
	f.mu.Unlock()

	log.Printf("streamer: writing %s (%s) to %q failed, download stopped: %v", t.Name(), h.HexString()[:8], dir, err)
	if handler != nil {
		handler(WriteFault{Torrent: t, Hash: h, Name: t.Name(), Dir: dir, Err: err, ReadOnly: errors.Is(err, errRelocatedReadOnly)})
	}
}

// RetryWrites lets a loaded torrent download data again after a write fault.
// A no-op when it never stopped. The engine also stops by itself when it cannot
// read the piece completion, so the flag is cleared even with no fault recorded.
func (s *Streamer) RetryWrites(h metainfo.Hash) {
	if s.client == nil {
		return
	}
	if t, ok := s.client.Torrent(h); ok {
		s.allowWrites(h, t)
	}
}

func (s *Streamer) allowWrites(h metainfo.Hash, t *torrent.Torrent) {
	s.faults.mu.Lock()
	defer s.faults.mu.Unlock()
	if cur := s.faults.byHash[h]; cur != nil && cur.t == t {
		cur.stopped, cur.since = false, time.Now()
	}
	t.AllowDataDownload()
}

// reopenWrites retries a stopped torrent the moment someone opens it again,
// instead of leaving the player waiting for the next automatic retry. Skipped
// when it could only fail again.
func (s *Streamer) reopenWrites(h metainfo.Hash) {
	s.faults.mu.Lock()
	cur := s.faults.byHash[h]
	if cur == nil || !cur.stopped || errors.Is(cur.err, errRelocatedReadOnly) {
		s.faults.mu.Unlock()
		return
	}
	f := *cur
	s.faults.mu.Unlock()
	if errors.Is(f.err, syscall.ENOSPC) && s.stillFull(f.dir) {
		return
	}
	s.allowWrites(h, f.t)
}

// retryFaultedWrites is the gc tick's pass: it retries the stopped torrents
// whose wait elapsed (a full disk must first show free space, typically after
// an LRU eviction) and forgets the ones that recovered or were dropped.
func (s *Streamer) retryFaultedWrites(now time.Time) {
	for h, f := range s.dueFaults(now) {
		if errors.Is(f.err, syscall.ENOSPC) && s.stillFull(f.dir) {
			continue
		}
		log.Printf("streamer: retrying writes of %s (%s)", f.t.Name(), h.HexString()[:8])
		s.allowWrites(h, f.t)
	}
}

func (s *Streamer) dueFaults(now time.Time) map[metainfo.Hash]writeFaultState {
	due := map[metainfo.Hash]writeFaultState{}
	s.faults.mu.Lock()
	defer s.faults.mu.Unlock()
	for h, f := range s.faults.byHash {
		live, ok := s.client.Torrent(h)
		elapsed := now.Sub(f.since) >= f.wait
		switch {
		case !ok || live != f.t, !f.stopped && elapsed:
			delete(s.faults.byHash, h)
		case f.stopped && elapsed && !errors.Is(f.err, errRelocatedReadOnly):
			// A relocated file refuses writes by design: retrying would only
			// re-request, forever, a piece that is never going to be repaired.
			due[h] = *f
		}
	}
	return due
}

func (s *Streamer) stillFull(dir string) bool {
	free := s.faults.free
	if free == nil {
		free = diskutil.BoundedUsage
	}
	n, known := free(dir)
	return known && n < writeRetryFree
}
