package streamer

import (
	"context"
	"errors"
	"strings"

	"github.com/anacrolix/torrent"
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
	t, err := s.addMagnet(src, nil)
	if err != nil {
		return metainfo.Hash{}, err
	}
	if _, err := s.finishOpen(ctx, t, nil, true); err != nil {
		return metainfo.Hash{}, err
	}
	s.reopenWrites(m.InfoHash)
	s.releaseResolved(t)
	if s.loadCachedMetainfo(m.InfoHash) == nil {
		return metainfo.Hash{}, errors.New("streamer: the metainfo could not be cached")
	}
	return m.InfoHash, nil
}

// Release only the entry registered exclusively for previews. The access
// timestamp is captured at registration, before any database or cache work.
func (s *Streamer) releaseResolved(t *torrent.Torrent) {
	s.addGate.Lock()
	defer s.addGate.Unlock()
	h := t.InfoHash()
	s.mu.Lock()
	e := s.active[h]
	if e == nil || e.t != t || e.resolvedAt.IsZero() {
		s.mu.Unlock()
		return
	}
	at := e.resolvedAt
	s.mu.Unlock()
	s.dropProbeEntry(h, e, at)
}
