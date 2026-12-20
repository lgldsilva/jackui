package publicationbridge

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"sync"
	"time"

	"github.com/anacrolix/torrent/metainfo"

	"github.com/lgldsilva/jackui/internal/publicationpiecesstream"
	"github.com/lgldsilva/jackui/internal/publicationstream"
)

// entry is one torrent's slot: its Source once open, and the cleanup that
// runs exactly once, whoever triggers it (the body, idle eviction or
// Stager.Close).
type entry struct {
	s      *Stager
	hash   metainfo.Hash
	dir    string
	src    *publicationstream.Source
	cancel context.CancelFunc
	port   int // allocated swarm listen port (0 = ephemeral/loopback)

	// Guarded by s.mu:
	inUse     bool
	gen       uint64
	idleTimer *time.Timer

	closeOnce   sync.Once
	releaseOnce sync.Once
}

// close closes the Source exactly once; a concurrent caller waits for the
// first to finish, so nothing removes the directory under a live client.
func (e *entry) close() {
	e.closeOnce.Do(func() {
		e.s.mu.Lock()
		src, cancel := e.src, e.cancel
		e.s.mu.Unlock()
		if src != nil {
			_ = src.Close()
		}
		if cancel != nil {
			cancel()
		}
	})
}

// destroy closes the Source, removes the cache directory and frees the
// slot — in that order, so a new Source never meets a directory being
// removed.
func (e *entry) destroy() {
	e.releaseOnce.Do(func() {
		e.close()
		e.s.releaseSwarmPort(e.port)
		_ = os.RemoveAll(e.dir)
		e.s.mu.Lock()
		if e.idleTimer != nil {
			e.idleTimer.Stop()
			e.idleTimer = nil
		}
		if e.s.open[e.hash] == e {
			delete(e.s.open, e.hash)
		}
		e.s.mu.Unlock()
	})
}

// releaseEntry either parks e in idle state for IdleTTL so the next file of
// the same torrent reuses its Source, or destroys it immediately when reuse
// is disabled or the stager is closing.
func (s *Stager) releaseEntry(e *entry) {
	if s.cfg.IdleTTL <= 0 {
		e.destroy()
		return
	}
	s.mu.Lock()
	if s.closed || e.src == nil || s.open[e.hash] != e {
		s.mu.Unlock()
		e.destroy()
		return
	}
	e.inUse = false
	e.gen++
	gen := e.gen
	e.idleTimer = time.AfterFunc(s.cfg.IdleTTL, func() { s.evictIdle(e, gen) })
	s.mu.Unlock()
}

// evictIdle destroys e only if it is still the same idle cycle.
func (s *Stager) evictIdle(e *entry, gen uint64) {
	s.mu.Lock()
	if s.closed || s.open[e.hash] != e || e.inUse || e.gen != gen {
		s.mu.Unlock()
		return
	}
	e.inUse = true
	e.idleTimer = nil
	s.mu.Unlock()
	e.destroy()
}

// evictOtherIdle detaches every idle entry for a different torrent so the
// stager keeps at most one idle Source's cache alive at a time.
func (s *Stager) evictOtherIdleLocked(keep metainfo.Hash) []*entry {
	var victims []*entry
	for h, e := range s.open {
		if h == keep || e.inUse || e.src == nil {
			continue
		}
		if e.idleTimer != nil {
			e.idleTimer.Stop()
			e.idleTimer = nil
		}
		e.inUse = true
		victims = append(victims, e)
	}
	return victims
}

// acquire takes the torrent's slot and opens its Source, or reuses an idle
// Source for the same torrent when IdleTTL is enabled. The slot is taken
// under the lock, the Source is opened outside it (a cache re-hash may take
// a while), so a second open of the same torrent is ErrBusy at once and
// opens of other torrents never wait on it. The open ends with the attempt
// (ctx); the Source, once open, lives on the stager's context.
func (s *Stager) acquire(ctx context.Context, adm *publicationpiecesstream.Admitted) (*entry, error) {
	hash := adm.InfoHash()
	s.mu.Lock()
	if s.closed {
		s.mu.Unlock()
		return nil, ErrClosed
	}
	if existing, busy := s.open[hash]; busy {
		if !existing.inUse && existing.src != nil && s.cfg.IdleTTL > 0 {
			if existing.idleTimer != nil {
				existing.idleTimer.Stop()
				existing.idleTimer = nil
			}
			existing.inUse = true
			existing.gen++
			s.mu.Unlock()
			return existing, nil
		}
		s.mu.Unlock()
		return nil, fmt.Errorf("%w: torrent %s already has an open body", publicationstream.ErrBusy, hash.HexString())
	}
	var victims []*entry
	if s.cfg.IdleTTL > 0 {
		victims = s.evictOtherIdleLocked(hash)
	}
	e := &entry{s: s, hash: hash, dir: filepath.Join(s.cfg.CacheRoot, hash.HexString()), inUse: true}
	s.open[hash] = e
	s.mu.Unlock()
	for _, v := range victims {
		v.destroy()
	}
	if s.beforeOpen != nil {
		s.beforeOpen()
	}
	srcCtx, cancel := context.WithCancel(s.ctx)
	stop := context.AfterFunc(ctx, cancel)
	swarmCfg := s.swarmFor(srcCtx, adm.Metainfo())
	e.port = s.allocateSwarmPort(swarmCfg)
	if swarmCfg != nil {
		swarmCfg.ListenPort = e.port
	}
	src, err := publicationstream.New(srcCtx, publicationstream.Config{Metainfo: adm.Metainfo(), CacheDir: e.dir,
		Capacity: s.cfg.Capacity, Peers: s.cfg.Peers, StallTimeout: s.cfg.StallTimeout, Budget: s.cfg.DiskBudget,
		Swarm: swarmCfg})
	attemptLive := stop()
	s.mu.Lock()
	e.src, e.cancel = src, cancel
	closed := s.closed
	s.mu.Unlock()
	switch {
	case !attemptLive:
		e.destroy()
		return nil, ctx.Err()
	case closed: // Close cancels an open in progress: report why
		e.destroy()
		return nil, ErrClosed
	case err != nil:
		e.destroy()
		return nil, err
	}
	return e, nil
}
