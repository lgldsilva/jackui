package streamer

import (
	"cmp"
	"log/slog"
	"reflect"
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
	t    *torrent.Torrent
	gate *seedGate
	// seed is the handle it stands next to: its files are read, and one opened
	// again may have found them elsewhere.
	seed *torrent.Torrent
	// tiers is what the .torrent lists, announced the part of it in use.
	tiers, announced [][]string
	from             replacement
}

// SyncTwins runs the uploaded replacements (SaveReplacement) of the seeds in
// wanted, by info hash, with the owners who seed them now, and closes the others.
func (s *Streamer) SyncTwins(wanted map[metainfo.Hash][]int64) {
	if s.client == nil {
		return
	}
	saved := s.replacements()
	keep := map[metainfo.Hash]bool{}
	for old, of := range saved {
		for _, r := range s.usable(old, of, wanted[old]) {
			if keep[old] = s.keepTwin(old, r); keep[old] {
				break
			}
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

// usable orders the replacements of the owners who seed old now. They hold the
// same torrent, which one client opens once: the one running goes first.
func (s *Streamer) usable(old metainfo.Hash, saved []replacement, owners []int64) []replacement {
	saved = slices.DeleteFunc(saved, func(r replacement) bool { return !slices.Contains(owners, r.owner) })
	if tw := s.twinOf(old); tw != nil {
		slices.SortStableFunc(saved, func(a, b replacement) int {
			return cmp.Compare(rank(a, tw), rank(b, tw))
		})
	}
	return saved
}

func rank(r replacement, running *seedTwin) int {
	if r.owner == running.from.owner {
		return 0
	}
	return 1
}

// keepTwin reports whether old's twin runs, opening it when needed.
func (s *Streamer) keepTwin(old metainfo.Hash, r replacement) bool {
	seed, layout := s.relocatedSeed(old)
	if seed == nil {
		return false
	}
	if tw := s.twinOf(old); tw != nil && tw.from == r && tw.seed == seed && !isClosed(tw.t) && reflect.DeepEqual(s.seedTiers(tw.tiers), tw.announced) {
		if active, ok := s.activeFiles(old); ok {
			if unchecked := tw.gate.reselect(tw.t, active); len(unchecked) > 0 {
				go s.checkPieces(tw.t, unchecked)
			}
		}
		return true
	}
	if !s.verdictsKnown(seed) {
		return false
	}
	mi, err := r.load()
	if err != nil {
		slog.Error("streamer: read a replacement .torrent", "torrent", old.HexString()[:8], "err", err)
		return false
	}
	tw := &seedTwin{seed: seed, tiers: mi.UpvertedAnnounceList(), from: r}
	return s.openTwin(old, tw, mi, layout)
}

func (s *Streamer) openTwin(old metainfo.Hash, tw *seedTwin, mi *metainfo.MetaInfo, layout map[int]string) bool {
	// Again: the .torrent of the old hash may have changed on disk since.
	if err := s.checkReplacement(old, mi); err != nil {
		slog.Warn("streamer: a replacement .torrent is not usable", "torrent", old.HexString()[:8], "err", err)
		return false
	}
	info, err := mi.UnmarshalInfo()
	if err != nil || !coversFiles(&info, layout) {
		return false
	}
	spec := torrent.TorrentSpecFromMetaInfo(mi)
	spec.Trackers = s.seedTiers(tw.tiers)
	spec.Webseeds, spec.DhtNodes = nil, nil
	st := s.storageFromLayout(&info, old, layout)
	spec.Storage = st

	s.twinMu.Lock()
	defer s.twinMu.Unlock()
	s.closeTwinLocked(old)
	if s.inClient(spec.InfoHash) {
		return false // somebody opened the new torrent by itself
	}
	// A stop closes the twin after the seed (drop): one opened from here on is
	// seen by it, and a seed already stopped by this.
	if seed, _ := s.relocatedSeed(old); seed != tw.seed {
		return false
	}
	t, _, err := s.openSpec(spec, func() error { return s.keepAllowed(spec) })
	if err != nil {
		slog.Warn("streamer: open a replacement torrent", "torrent", old.HexString()[:8], "err", err)
		return false
	}
	s.endAddWait(spec.InfoHash)
	if s.twins == nil {
		s.twins = map[metainfo.Hash]*seedTwin{}
	}
	tw.t, tw.gate, tw.announced = t, gateOf(st), spec.Trackers
	s.twins[old] = tw
	slog.Info("streamer: seeding through the replacement .torrent", "torrent", old.HexString()[:8], "replacement", spec.InfoHash.HexString()[:8])
	return true
}

// keepAllowed leaves out the trackers that left the settings since spec was made.
func (s *Streamer) keepAllowed(spec *torrent.TorrentSpec) error {
	if spec.Trackers = s.seedTiers(spec.Trackers); len(spec.Trackers) == 0 {
		return ErrReplacementTracker
	}
	return nil
}

// relocatedSeed is the running handle of hash that reads its files from their
// final place, and where each is; nil when there is none.
func (s *Streamer) relocatedSeed(hash metainfo.Hash) (*torrent.Torrent, map[int]string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	e := s.active[hash]
	if e == nil || e.t == nil || s.relocatedTorrents[hash] != e.t {
		return nil, nil
	}
	return e.t, s.relocatedLayouts[hash]
}

// verdictsKnown: every piece of the seed was judged, and where a twin finds it.
// One opened earlier would read the files from Drive a second time.
func (s *Streamer) verdictsKnown(seed *torrent.Torrent) bool {
	if s.dlPieceCompletion == nil {
		slog.Warn("streamer: no piece database, replacement torrents stay closed")
		return false
	}
	return !slices.ContainsFunc(seed.PieceStateRuns(), func(r torrent.PieceStateRun) bool { return !r.Ok || r.Checking })
}

func coversFiles(info *metainfo.Info, layout map[int]string) bool {
	for i, f := range info.UpvertedFiles() {
		if f.Length > 0 && layout[i] == "" {
			return false
		}
	}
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
