package publicationbridge

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"sync"

	"github.com/anacrolix/torrent/metainfo"

	"github.com/lgldsilva/jackui/internal/publicationpiecesstream"
	"github.com/lgldsilva/jackui/internal/publicationstream"
)

// entry is one torrent's slot: its Source once open, and the cleanup that
// runs exactly once, whoever triggers it (the body or Stager.Close).
type entry struct {
	s      *Stager
	hash   metainfo.Hash
	dir    string
	src    *publicationstream.Source
	cancel context.CancelFunc
	port   int // allocated swarm listen port (0 = ephemeral/loopback)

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

// release closes the Source, removes the cache directory and frees the
// slot — in that order, so a new Source never meets a directory being
// removed.
func (e *entry) release() {
	e.releaseOnce.Do(func() {
		e.close()
		e.s.releaseSwarmPort(e.port)
		_ = os.RemoveAll(e.dir)
		e.s.mu.Lock()
		delete(e.s.open, e.hash)
		e.s.mu.Unlock()
	})
}

// acquire takes the torrent's slot and opens its Source. The slot is taken
// under the lock, the Source is opened outside it (a cache re-hash may take
// a while), so a second open of the same torrent is ErrBusy at once and
// opens of other torrents never wait on it. The open ends with the attempt
// (ctx); the Source, once open, lives on the stager's context.
func (s *Stager) acquire(ctx context.Context, adm *publicationpiecesstream.Admitted) (*entry, error) {
	hash := adm.InfoHash()
	e := &entry{s: s, hash: hash, dir: filepath.Join(s.cfg.CacheRoot, hash.HexString())}
	s.mu.Lock()
	switch _, busy := s.open[hash]; {
	case s.closed:
		s.mu.Unlock()
		return nil, ErrClosed
	case busy:
		s.mu.Unlock()
		return nil, fmt.Errorf("%w: torrent %s already has an open body", publicationstream.ErrBusy, hash.HexString())
	}
	s.open[hash] = e
	s.mu.Unlock()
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
		e.release()
		return nil, ctx.Err()
	case closed: // Close cancels an open in progress: report why
		e.release()
		return nil, ErrClosed
	case err != nil:
		e.release()
		return nil, err
	}
	return e, nil
}
