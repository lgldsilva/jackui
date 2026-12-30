package streamer

import (
	"database/sql"
	"errors"
	"net/url"
	"slices"
	"sync"
	"weak"

	"github.com/anacrolix/torrent"
	"github.com/anacrolix/torrent/metainfo"
	infohashv2 "github.com/anacrolix/torrent/types/infohash-v2"
)

// A Drive publication of a completed download reads it from this node's own
// client over loopback, and the engine adds those bytes to the upload total it
// announces. A private site punishes upload that never reached its swarm, so
// the two never meet on one handle: a protected torrent is not served over
// loopback, and a handle that was does not get a protected tracker.
var (
	// ErrProtectedTorrent: the torrent is private or announces to a protected
	// tracker, so it is not read over loopback.
	ErrProtectedTorrent = errors.New("private or protected-tracker torrent: not served over loopback")
	// ErrLoopbackServed: the open torrent already served a publication; its
	// upload total must not reach a protected tracker.
	ErrLoopbackServed = errors.New("this torrent was just published to Drive from this server; close it and add it again to use a private tracker")
)

// ProtectedTorrent reports whether the node knows the torrent as private or as
// announcing to a protected tracker, from its cached .torrent or the open handle.
func (s *Streamer) ProtectedTorrent(h metainfo.Hash) bool {
	s.loopbackMu.Lock()
	defer s.loopbackMu.Unlock()
	return s.protectedTorrentLocked(h)
}

func (s *Streamer) protectedTorrentLocked(h metainfo.Hash) bool {
	if s.protectedHashes[h] {
		return true
	}
	if mi := s.loadCachedMetainfo(h); mi != nil {
		if privateInfoBytes(mi.InfoBytes) || s.protectedTiers(mi.UpvertedAnnounceList()) || s.protectedTiers([][]string{{mi.Announce}}) {
			return true
		}
	}
	if s.client == nil {
		return false
	}
	t, ok := s.client.Torrent(h)
	return ok && (s.protectedHashes[t.InfoHash()] || s.protectedHandle(t))
}

func (s *Streamer) protectedHandle(t *torrent.Torrent) bool {
	info := t.Info()
	return (info != nil && info.Private != nil && *info.Private) || s.protectedTiers([][]string{announcesOf(t)})
}

func (s *Streamer) protectedTiers(tiers [][]string) bool {
	return protectedAnnounces(tiers) || len(s.seedTiers(tiers)) > 0
}

// ProtectedMagnet checks a recorded download source without resolving the URI.
func (s *Streamer) ProtectedMagnet(raw string) bool {
	u, err := url.Parse(magnetSource(raw))
	return err == nil && u.Scheme == "magnet" && s.protectedTiers([][]string{u.Query()["tr"]})
}

// A seed can have a tracker no longer in the cache. A pinned public seed is
// also persisted, so the existence of a row alone cannot decide this.
func (s *Streamer) seedSource(h metainfo.Hash) (string, error) {
	if s.seeds == nil || s.seeds.db == nil {
		return "", nil
	}
	ctx, cancel := dbCtx()
	defer cancel()
	var magnet string
	err := s.seeds.db.QueryRowContext(ctx, "SELECT magnet FROM seeds WHERE info_hash = ?", h.HexString()).Scan(&magnet)
	if errors.Is(err, sql.ErrNoRows) {
		return "", nil
	}
	return magnet, err
}

// loopbackServe is what the node served over loopback of one torrent: the last
// handle that did, and how many publications are reading it now.
type loopbackServe struct {
	handle weak.Pointer[torrent.Torrent]
	open   int
}

// ServeLoopback offers file index of an open torrent to this node's own
// loopback peer until release is called (OfferFile), or refuses a protected
// torrent. Check recorded download magnets against the current seed policy
// while holding the same lock as policy changes, without doing SQL here.
// From here on the handle takes no protected tracker.
func (s *Streamer) ServeLoopback(h metainfo.Hash, index int, recorded ...string) (release func(), err error) {
	magnet, err := s.seedSource(h)
	if err != nil {
		return nil, err
	}
	s.loopbackMu.Lock()
	defer s.loopbackMu.Unlock()
	if s.client == nil {
		return nil, ErrTorrentNotActive
	}
	t, ok := s.client.Torrent(h)
	if !ok || t.Info() == nil {
		return nil, ErrTorrentNotActive
	}
	if slices.ContainsFunc(recorded, s.ProtectedMagnet) || s.ProtectedMagnet(magnet) ||
		s.protectedTorrentLocked(h) || (h != t.InfoHash() && s.protectedTorrentLocked(t.InfoHash())) {
		return nil, ErrProtectedTorrent
	}
	serve := s.beginLoopbackLocked(t)
	hide := s.OfferFile(h, index)
	return sync.OnceFunc(func() {
		hide()
		s.endLoopback(h, serve)
	}), nil
}

// A hybrid torrent can be addressed by either short hash. Keep both
// names reserved even if the handle is dropped while a reader is active.
func (s *Streamer) beginLoopbackLocked(t *torrent.Torrent) *loopbackServe {
	if s.loopback == nil {
		s.loopback = map[metainfo.Hash]*loopbackServe{}
	}
	h := t.InfoHash()
	serve := s.loopback[h]
	if serve == nil {
		serve = &loopbackServe{}
		s.loopback[h] = serve
		if t.Info().HasV2() {
			v2 := infohashv2.HashBytes(t.Metainfo().InfoBytes)
			s.loopback[*v2.ToShort()] = serve
		}
	}
	serve.handle = weak.Make(t)
	serve.open++
	return serve
}

func (s *Streamer) purgeLoopback() {
	s.loopbackMu.Lock()
	defer s.loopbackMu.Unlock()
	for h, old := range s.loopback {
		if old.open == 0 && old.handle.Value() == nil {
			delete(s.loopback, h)
		}
	}
}

// endLoopback also marks the handle open now: the torrent may have been closed
// and opened again under the reader, which then read from the new handle.
func (s *Streamer) endLoopback(h metainfo.Hash, serve *loopbackServe) {
	s.loopbackMu.Lock()
	defer s.loopbackMu.Unlock()
	serve.open--
	if t, ok := s.client.Torrent(h); ok {
		serve.handle = weak.Make(t)
	}
}

// specHashes covers both lookups made by AddTorrentOpt, including a v2-only
// magnet targeting an already open hybrid torrent.
func specHashes(spec *torrent.TorrentSpec) []metainfo.Hash {
	var hashes []metainfo.Hash
	if !spec.InfoHash.IsZero() {
		hashes = append(hashes, spec.InfoHash)
	}
	if spec.InfoHashV2.Ok {
		hashes = append(hashes, *spec.InfoHashV2.Value.ToShort())
	}
	return hashes
}

// Magnet metadata fetched by the engine can bring its own trackers. Its
// default callback calls MergeSpec directly, bypassing addSpec.
func (s *Streamer) mergeSourceMetainfo(t *torrent.Torrent, mi *metainfo.MetaInfo) error {
	spec, err := torrent.TorrentSpecFromMetaInfoErr(mi)
	if err != nil {
		return err
	}
	hashes := append(specHashes(spec), t.InfoHash())
	return s.withTrackers(hashes, spec.Trackers, func() error { return t.MergeSpec(spec) })
}

func (s *Streamer) servedLocked(h metainfo.Hash) bool {
	t, ok := s.client.Torrent(h)
	if serve := s.loopback[h]; serve != nil && serve.open > 0 {
		return true
	}
	if !ok {
		return false
	}
	// The same live handle can have a v1 and a v2 hash.
	serve := s.loopback[t.InfoHash()]
	return serve != nil && (serve.open > 0 || serve.handle == weak.Make(t))
}

// Serialize tracker attachment with both publication and seed policy changes.
// Keep protected hashes after tracker removal: the delayed stopped announce
// can still use a later counter from the same hash.
func (s *Streamer) withTrackers(hashes []metainfo.Hash, tiers [][]string, add func() error) error {
	s.loopbackMu.Lock()
	defer s.loopbackMu.Unlock()
	protected := s.protectedTiers(tiers)
	if protected {
		for _, h := range hashes {
			if s.servedLocked(h) {
				return ErrLoopbackServed
			}
		}
	}
	err := add()
	if len(tiers) != 0 {
		s.recordAttachments(hashes, tiers, protected, err)
	}
	return err
}

// EditTrackers adds tiers to an open torrent, or replaces its trackers with them.
func (s *Streamer) EditTrackers(h metainfo.Hash, tiers [][]string, replace bool) error {
	if s.client == nil {
		return ErrTorrentNotActive
	}
	s.twinMu.Lock()
	defer s.twinMu.Unlock()
	for _, tw := range s.twins {
		if tw.t.InfoHash() == h {
			return ErrTorrentNotActive
		}
	}
	return s.withTrackers([]metainfo.Hash{h}, tiers, func() error {
		t, ok := s.client.Torrent(h)
		if !ok {
			return ErrTorrentNotActive
		}
		if replace {
			t.ModifyTrackers(tiers)
		} else {
			t.AddTrackers(tiers)
		}
		return nil
	})
}
