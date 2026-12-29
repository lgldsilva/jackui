package streamer

import (
	"log/slog"
	"slices"

	"github.com/anacrolix/torrent"
	"github.com/anacrolix/torrent/metainfo"
)

// A tracker may issue the .torrent of a release again: the same files and
// pieces under another info hash, and it refuses the old one. A twin is that new
// torrent, opened next to the seed it stands for and reading the same files
// through the same layout, selection and piece verdicts. The old torrent stays
// what every row, link and goal refers to, so nothing recorded about it changes.
//
// A twin is not in s.active: it is no torrent of its own to list, persist, reap
// or judge. SyncTwins opens and closes it, and it gives way to anybody who adds
// the new torrent (addSpec): a download must not find itself complete in files
// it does not own.
type seedTwin struct {
	t     *torrent.Torrent
	gate  *seedGate
	tiers [][]string
	from  replacement
}

// SyncTwins runs the uploaded replacements (SaveReplacement) of the seeds in
// wanted, by info hash, with the owners who seed them now, and closes the others.
func (s *Streamer) SyncTwins(wanted map[metainfo.Hash][]int64) {
	if s.client == nil {
		return
	}
	saved := s.replacements()
	keep := map[metainfo.Hash]bool{}
	for old, r := range saved {
		if slices.Contains(wanted[old], r.owner) && s.IsRelocated(old) {
			keep[old] = s.keepTwin(old, r)
		}
	}
	s.twinMu.Lock()
	defer s.twinMu.Unlock()
	for old := range s.twins {
		if !keep[old] {
			s.closeTwinLocked(old)
		}
	}
}

// keepTwin reports whether old's twin runs, opening it when needed.
func (s *Streamer) keepTwin(old metainfo.Hash, r replacement) bool {
	if tw := s.twinOf(old); tw != nil && tw.from == r && !isClosed(tw.t) {
		if len(s.seedTiers(tw.tiers)) == 0 {
			return false // its tracker left the settings
		}
		if active, ok := s.activeFiles(old); ok {
			if unchecked := tw.gate.reselect(tw.t, active); len(unchecked) > 0 {
				go s.checkPieces(tw.t, unchecked)
			}
		}
		return true
	}
	mi, err := r.load()
	if err != nil {
		slog.Error("streamer: read a replacement .torrent", "torrent", old.HexString()[:8], "err", err)
		return false
	}
	return s.openTwin(old, r, mi)
}

func (s *Streamer) openTwin(old metainfo.Hash, r replacement, mi *metainfo.MetaInfo) bool {
	// Again: the .torrent of the old hash may have changed on disk since.
	if err := s.checkReplacement(old, mi); err != nil {
		slog.Warn("streamer: a replacement .torrent is not usable", "torrent", old.HexString()[:8], "err", err)
		return false
	}
	info, err := mi.UnmarshalInfo()
	if err != nil {
		return false
	}
	spec := torrent.TorrentSpecFromMetaInfo(mi)
	spec.Trackers = s.seedTiers(spec.Trackers)
	spec.Webseeds, spec.DhtNodes = nil, nil
	st := s.storageFromLayout(&info, old, s.relocatedLayout(&info, old))
	spec.Storage = st

	s.twinMu.Lock()
	defer s.twinMu.Unlock()
	s.closeTwinLocked(old)
	if s.inClient(spec.InfoHash) {
		return false // somebody opened the new torrent by itself
	}
	t, _, err := s.openSpec(spec)
	if err != nil {
		slog.Warn("streamer: open a replacement torrent", "torrent", old.HexString()[:8], "err", err)
		return false
	}
	s.endAddWait(spec.InfoHash)
	if s.twins == nil {
		s.twins = map[metainfo.Hash]*seedTwin{}
	}
	s.twins[old] = &seedTwin{t: t, gate: gateOf(st), tiers: spec.Trackers, from: r}
	slog.Info("streamer: seeding through the replacement .torrent", "torrent", old.HexString()[:8], "replacement", spec.InfoHash.HexString()[:8])
	return true
}

func (s *Streamer) twinOf(old metainfo.Hash) *seedTwin {
	s.twinMu.Lock()
	defer s.twinMu.Unlock()
	return s.twins[old]
}

// closeTwin stops the twin of a torrent that stopped.
func (s *Streamer) closeTwin(old metainfo.Hash) {
	s.twinMu.Lock()
	defer s.twinMu.Unlock()
	s.closeTwinLocked(old)
}

func (s *Streamer) closeTwinLocked(old metainfo.Hash) {
	tw := s.twins[old]
	if tw == nil {
		return
	}
	delete(s.twins, old)
	s.dropOrphan(tw.t)
	s.refusals.forget(tw.t.InfoHash())
}

// yieldTwinLocked closes the twins that are one of hashes: somebody adds it.
func (s *Streamer) yieldTwinLocked(hashes []metainfo.Hash) {
	for old, tw := range s.twins {
		if slices.Contains(hashes, tw.t.InfoHash()) {
			s.closeTwinLocked(old)
		}
	}
}

func (s *Streamer) twinCount() int {
	s.twinMu.Lock()
	defer s.twinMu.Unlock()
	return len(s.twins)
}

func isClosed(t *torrent.Torrent) bool {
	select {
	case <-t.Closed():
		return true
	default:
		return false
	}
}
