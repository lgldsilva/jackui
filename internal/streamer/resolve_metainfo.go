package streamer

import (
	"context"
	"errors"
	"strings"
	"time"

	"github.com/anacrolix/torrent/metainfo"
)

var errNotMagnet = errors.New("streamer: resolve needs a magnet link")

// ResolveMetainfo makes sure the node's .metainfo cache holds the torrent's
// metainfo without asking for any content: a cached copy answers at once;
// otherwise the magnet is added (an Add wants no piece by itself), and the
// handle is released right after unless something else took it meanwhile —
// the health probe's rule (dropProbeEntry). A torrent that was already
// active is left as it was.
func (s *Streamer) ResolveMetainfo(ctx context.Context, magnet string) (metainfo.Hash, error) {
	src := cleanSource(magnet)
	if !strings.HasPrefix(src, magnetPrefix) {
		return metainfo.Hash{}, errNotMagnet
	}
	m, err := metainfo.ParseMagnetUri(src)
	if err != nil || m.InfoHash.IsZero() {
		return metainfo.Hash{}, errNotMagnet
	}
	if s.loadCachedMetainfo(m.InfoHash) != nil {
		return m.InfoHash, nil
	}
	s.mu.Lock()
	_, wasActive := s.active[m.InfoHash]
	s.mu.Unlock()
	if _, err := s.Add(ctx, src); err != nil {
		return metainfo.Hash{}, err
	}
	if !wasActive {
		s.releaseResolved(m.InfoHash)
	}
	if s.loadCachedMetainfo(m.InfoHash) == nil {
		return metainfo.Hash{}, errors.New("streamer: the metainfo could not be cached")
	}
	return m.InfoHash, nil
}

// releaseResolved drops the handle a resolve registered, under the probe's
// guard: same entry, untouched since, no viewer, no download protection —
// and no other Add of the same torrent still waiting on it.
func (s *Streamer) releaseResolved(h metainfo.Hash) {
	s.mu.Lock()
	if s.addWaiters[h] > 0 {
		s.mu.Unlock()
		return
	}
	e := s.active[h]
	var la time.Time
	if e != nil {
		la = e.lastAccess
	}
	s.mu.Unlock()
	s.dropProbeEntry(h, e, la)
}
