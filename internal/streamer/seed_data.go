package streamer

import (
	"log"

	"github.com/anacrolix/torrent"
	"github.com/anacrolix/torrent/metainfo"
)

// seedDataState says whether a torrent holds any verified piece on this node.
type seedDataState int

const (
	// seedDataUnknown: no metadata yet, or pieces are still being checked.
	seedDataUnknown seedDataState = iota
	// seedDataNone: every piece state is known and none is complete.
	seedDataNone
	// seedDataSome: at least one piece is complete.
	seedDataSome
)

// pieceRun is the slice of anacrolix's PieceStateRun the decision needs.
type pieceRun struct {
	complete, known, checking bool
}

// classifyPieceRuns is the pure decision behind seedData: any complete piece
// means data; any piece still checking or of unknown completion keeps the
// answer open; otherwise the torrent has nothing on this node.
func classifyPieceRuns(runs []pieceRun) seedDataState {
	unknown := len(runs) == 0
	for _, r := range runs {
		if r.complete {
			return seedDataSome
		}
		if r.checking || !r.known {
			unknown = true
		}
	}
	if unknown {
		return seedDataUnknown
	}
	return seedDataNone
}

// seedData reads t's piece states (takes the client lock, like Metainfo).
func seedData(t *torrent.Torrent) seedDataState {
	if t == nil || t.Info() == nil {
		return seedDataUnknown
	}
	src := t.PieceStateRuns()
	runs := make([]pieceRun, 0, len(src))
	for _, r := range src {
		runs = append(runs, pieceRun{
			complete: r.Complete,
			known:    r.Ok,
			checking: r.Checking || r.Hashing || r.QueuedForHash || r.Marking,
		})
	}
	return classifyPieceRuns(runs)
}

// ghostTicks is how many gc ticks in a row a seed-tracker torrent must show
// no data before it counts as a ghost: a disk or mount that is late at boot
// reads as empty for a while, and a real seed must survive that.
const ghostTicks = 3

// SeedHasDownload reports whether a download row (any status) exists for the
// hash: a torrent somebody downloads or downloaded is never taken for a ghost,
// even while its files are unreachable (mount missing).
type SeedHasDownload func(hash metainfo.Hash) bool

// SetSeedHasDownload wires the downloads-store check used by tickSeeds.
func (s *Streamer) SetSeedHasDownload(f SeedHasDownload) {
	s.mu.Lock()
	s.seedHasDownload = f
	s.mu.Unlock()
}

type seedCandidate struct {
	hash      metainfo.Hash
	e         *entry
	t         *torrent.Torrent // e.t copied under s.mu (registerTorrent rewrites it)
	persisted bool
	relocated bool
}

// tickSeeds runs on every gc tick. A seed-tracker torrent that got its first
// verified piece since it was added is persisted now (registerTorrent only
// persists what already has data). One that shows no data for ghostTicks
// ticks in a row, has no download row and does not read a relocated copy is
// a ghost: it was only opened to read its file list (the download modal
// before a Drive upload another node runs), so its seed record is forgotten
// and shouldKeepSeeding stops protecting it from the idle reaper. Before, the
// primary resumed such torrents at every boot and listed them as active
// torrents next to the Drive card.
func (s *Streamer) tickSeeds() {
	if s.seeds == nil {
		return
	}
	cands, trackers, hasDownload := s.seedCandidates()
	for _, c := range cands {
		if matchesSeedTracker(announcesOf(c.t), trackers) {
			s.judgeSeed(c, hasDownload)
		}
	}
}

// judgeSeed applies tickSeeds' rules to one seed-tracker candidate.
func (s *Streamer) judgeSeed(c seedCandidate, hasDownload SeedHasDownload) {
	switch seedData(c.t) {
	case seedDataSome:
		s.setGhost(c.e, 0, false)
		if !c.persisted && s.persistSeed(c.t) == nil {
			s.setPersisted(c.e, true)
		}
	case seedDataNone:
		if c.relocated || (hasDownload != nil && hasDownload(c.hash)) {
			s.setGhost(c.e, 0, false)
			return
		}
		if s.bumpGhost(c.e) {
			s.forgetDatalessSeed(c.hash)
			s.setPersisted(c.e, false)
		}
	default:
		s.setGhost(c.e, 0, false)
	}
}

// seedCandidates copies, under s.mu, the active torrents tickSeeds judges
// (pinned ones never are), so the anacrolix reads and DB calls run unlocked.
func (s *Streamer) seedCandidates() ([]seedCandidate, []string, SeedHasDownload) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if len(s.seedTrackers) == 0 {
		return nil, nil, nil
	}
	out := make([]seedCandidate, 0, len(s.active))
	for h, e := range s.active {
		if _, pinned := s.pinnedSeeds[h]; pinned || e.t == nil {
			continue
		}
		out = append(out, seedCandidate{hash: h, e: e, t: e.t, persisted: e.seedPersisted, relocated: s.relocatedTorrents[h] == e.t})
	}
	return out, append([]string(nil), s.seedTrackers...), s.seedHasDownload
}

func (s *Streamer) setPersisted(e *entry, v bool) {
	s.mu.Lock()
	e.seedPersisted = v
	s.mu.Unlock()
}

func (s *Streamer) setGhost(e *entry, ticks int, ghost bool) {
	s.mu.Lock()
	e.noDataTicks, e.ghost = ticks, ghost
	s.mu.Unlock()
}

// bumpGhost counts one more empty tick; true once e just became a ghost.
func (s *Streamer) bumpGhost(e *entry) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	e.noDataTicks++
	if e.ghost || e.noDataTicks < ghostTicks {
		return false
	}
	e.ghost = true
	return true
}

// announcesOf lists t's announce URLs (takes the client lock).
func announcesOf(t *torrent.Torrent) []string {
	mi := t.Metainfo()
	var anns []string
	for _, tier := range mi.UpvertedAnnounceList() {
		anns = append(anns, tier...)
	}
	return anns
}

// forgetDatalessSeed removes a ghost's persisted seed record. The torrent is
// left to the idle reaper, so a reader using it right now is not cut off.
func (s *Streamer) forgetDatalessSeed(h metainfo.Hash) {
	hex := h.HexString()
	dbc, cancel := dbCtx()
	defer cancel()
	if !s.seeds.Has(dbc, hex) {
		return
	}
	if err := s.seeds.Remove(dbc, hex); err != nil {
		log.Printf("streamer: forget data-less seed %s failed: %v", hex[:8], err)
		return
	}
	log.Printf("streamer: forgot seed %s: no data on this node", hex[:8])
}
