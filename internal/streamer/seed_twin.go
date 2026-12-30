package streamer

import (
	"cmp"
	"log/slog"
	"reflect"
	"slices"
	"sync"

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
	keep := map[metainfo.Hash]replacement{}
	status := map[replacement]string{}
	for old, of := range saved {
		for _, r := range of {
			status[r] = "waiting"
		}
		for _, r := range s.usable(old, of, wanted[old]) {
			if _, ok := keep[old]; ok {
				status[r] = "busy"
				continue
			}
			status[r] = s.keepTwin(old, r)
			if status[r] == "seeding" {
				keep[old] = r
			}
		}
	}
	s.finishTwins(keep, status)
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

// A running twin must meet the same conditions on every pass. Never hide
// pieces or start a second hash check on an already announced torrent.
func (s *Streamer) keepTwin(old metainfo.Hash, r replacement) string {
	seed, layout := s.relocatedSeed(old)
	if seed == nil {
		return "waiting"
	}
	if !s.verdictsKnown(seed) {
		return "incomplete"
	}
	tw := s.twinOf(old)
	if tw != nil && tw.from == r && tw.seed == seed && !isClosed(tw.t) && reflect.DeepEqual(s.seedTiers(tw.tiers), tw.announced) {
		active, _ := s.activeFiles(old)
		if slices.Contains(tw.gate.piecesOf(active, tw.t.NumPieces()), false) || !s.verdictsKnown(tw.t) {
			return "incomplete"
		}
		return "seeding"
	}
	if s.seedPaused(old) {
		return "waiting"
	}
	mi, err := r.load()
	if err != nil {
		return "invalid"
	}
	tw = &seedTwin{seed: seed, tiers: mi.UpvertedAnnounceList(), from: r}
	return s.openTwin(old, tw, mi, layout)
}

// Open without trackers or uploads. Even when the seed is complete, a mount
// may disappear or report a different size while the new storage opens.
func (s *Streamer) openTwin(old metainfo.Hash, tw *seedTwin, mi *metainfo.MetaInfo, layout map[int]string) string {
	if err := s.checkReplacement(old, mi); err != nil {
		return "invalid"
	}
	info, err := mi.UnmarshalInfo()
	if err != nil || !coversFiles(&info, layout) {
		return "unavailable"
	}
	spec := &torrent.TorrentSpec{AddTorrentOpts: torrent.AddTorrentOpts{
		InfoHash: mi.HashInfoBytes(), InfoBytes: mi.InfoBytes,
		DisallowDataDownload:     true,
		DisallowDataUpload:       true,
		DisableInitialPieceCheck: true,
	}}
	st := s.storageFromLayout(&info, old, layout)
	st.completion.seed = old
	st.readFailed = sync.OnceFunc(func() { go s.suspendTwin(old, tw) })
	spec.Storage = st
	tw.gate = st.gate

	return s.startTwin(old, tw, spec)
}

func (s *Streamer) startTwin(old metainfo.Hash, tw *seedTwin, spec *torrent.TorrentSpec) string {
	s.twinMu.Lock()
	defer s.twinMu.Unlock()
	s.closeTwinLocked(old)
	if s.inClient(spec.InfoHash) {
		return "busy"
	}
	if seed, _ := s.relocatedSeed(old); seed != tw.seed || s.seedPaused(old) {
		return "waiting"
	}
	t, fresh, err := s.openSpec(spec, func() error { return nil })
	if err != nil {
		return "unavailable"
	}
	s.endAddWait(spec.InfoHash)
	if !fresh {
		return "busy"
	}
	tw.t = t
	if reason := s.announceTwin(old, tw, spec); reason != "seeding" {
		s.dropOrphan(t)
		s.refusals.forget(t.InfoHash())
		return reason
	}
	if s.twins == nil {
		s.twins = map[metainfo.Hash]*seedTwin{}
	}
	s.twins[old] = tw
	return "seeding"
}

// twinMu serializes this with normal adds and EditTrackers. withTrackers
// serializes the final allowlist check and attachment with policy changes.
func (s *Streamer) announceTwin(old metainfo.Hash, tw *seedTwin, spec *torrent.TorrentSpec) string {
	if !s.verdictsKnown(tw.t) {
		return "unavailable"
	}
	if !s.verdictsKnown(tw.seed) {
		return "incomplete"
	}
	spec.Trackers = tw.tiers
	if protectedAnnounces(spec.Trackers) || privateInfoBytes(spec.InfoBytes) {
		spec.Trackers = withoutFallbacks(spec.Trackers)
	}
	err := s.withTrackers(specHashes(spec), spec.Trackers, func() error {
		if err := s.keepAllowed(spec); err != nil {
			return err
		}
		s.mu.Lock()
		defer s.mu.Unlock()
		e := s.active[old]
		if e == nil || e.t != tw.seed || e.paused || s.relocatedTorrents[old] != e.t || isClosed(e.t) {
			return ErrTorrentNotActive
		}
		e.twin = tw.t
		tw.t.SetRateLimiters(e.limits.downTo, e.limits.upTo)
		tw.t.SetMaxEstablishedConns(s.connsForLocked(e))
		tw.announced = spec.Trackers
		tw.t.AllowDataUpload()
		tw.t.AddTrackers(tw.announced)
		return nil
	})
	if err == ErrReplacementTracker {
		return "invalid"
	}
	if err != nil {
		return "waiting"
	}
	return "seeding"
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

// Only settled, positive verdicts can be reused. Checking includes both
// queued and in-progress hashes, but not pending storage marks.
func (s *Streamer) verdictsKnown(seed *torrent.Torrent) bool {
	if s.dlPieceCompletion == nil {
		slog.Warn("streamer: no piece database, replacement torrents stay closed")
		return false
	}
	return seed.BytesMissing() == 0 && !slices.ContainsFunc(seed.PieceStateRuns(), func(r torrent.PieceStateRun) bool {
		return !r.Ok || !r.Complete || r.Err != nil || r.Hashing || r.QueuedForHash || r.Marking
	})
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
	s.mu.Lock()
	if e := s.active[old]; e != nil && e.twin == tw.t {
		e.twin = nil
	}
	s.mu.Unlock()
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
