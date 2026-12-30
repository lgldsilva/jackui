package streamer

import (
	"os"
	"path/filepath"
	"strings"

	g "github.com/anacrolix/generics"
	"github.com/anacrolix/torrent/metainfo"
	"github.com/anacrolix/torrent/storage"

	"github.com/lgldsilva/jackui/internal/boundedfs"
)

// relocatedStorage builds a per-torrent file storage whose paths resolve to each
// internal file's REAL on-disk location via the FilePathResolver. It lets
// anacrolix verify and SEED a download wherever its files actually live — e.g. a
// completed download moved out of the small SSD cache to bulk storage — instead
// of looking only under DataDir and re-downloading everything. Works for
// multi-file torrents (each file resolved by index) and survives renames (the
// resolver returns the actual path). Each torrent gets its own storage, so
// different torrents can live in different places.
//
// Returns nil — caller falls back to the default DataDir storage — when there's
// no resolver or no resolved file lives outside DataDir (where the default
// storage already points), so the normal streaming/download paths are unchanged.
// WHICH file is outside does not matter: a selection need not hold file 0.
// Relocated files are read-only (readOnlyClient): they are verified and seeded
// from disk but never written. The other files fall back to DataDir, stay
// writable and are not seeded (seedGate).
func (s *Streamer) relocatedStorage(info *metainfo.Info, hash metainfo.Hash) storage.ClientImpl {
	layout := s.relocatedLayout(info, hash)
	for _, p := range layout {
		if s.outsideDataDir(p) {
			return s.storageFromLayout(info, hash, layout)
		}
	}
	return nil
}

// layoutClient: hash is whose selection and piece verdicts count, the
// torrent being opened or the one it is a twin of.
func (s *Streamer) layoutClient(info *metainfo.Info, hash metainfo.Hash, layout map[int]string) readOnlyClient {
	relocated := newFileIndexSet()
	for i, p := range layout {
		if p != "" {
			relocated.add(i)
		}
	}
	active, _ := s.activeFiles(hash)
	completion := newLayoutCompletion(info, relocated, s.relocatedPieceCompletion())
	gate := newSeedGate(info, layout, active)
	completion.repair = &gate.repair
	return readOnlyClient{completion: &completion, relocated: relocated, layout: layout, gate: gate}
}

func (s *Streamer) storageFromLayout(info *metainfo.Info, hash metainfo.Hash, layout map[int]string) readOnlyClient {
	st := s.layoutClient(info, hash, layout)
	st.inner = storage.NewFileOpts(storage.NewFileClientOpts{
		// ClientBaseDir only roots the FilePathMaker fallback below.
		ClientBaseDir: s.cfg.DataDir,
		// Completion must come from a real hash check ("verify passes"), never
		// from file names: part files are OFF, because with them anacrolix (a)
		// marks a final-named file complete by size alone and (b) renames a file
		// that fails verification to <name>.part — making a user's bulk file
		// vanish. Completion persists in the shared download DB (distinct from the
		// default client's Bolt, so no lock clash), so only the first activation
		// hashes the bulk file; later boots/reseeds reuse the verdict. Pieces with
		// bytes in the piece cache are checked again on every activation.
		PieceCompletion: st.completion,
		UsePartFiles:    g.Some(false),
		// These files may live on a Drive mount. A page fault on a mapped file
		// keeps its scheduler slot (P) while the network answers, a read call
		// does not: with GOMAXPROCS=2 the two hashers of one pack left none
		// and every query and tick of the node crawled.
		DisableMmap: true,
		// Root the torrent at "/" so each file's absolute real path is used
		// verbatim (joined under "/", it stays a valid sub-path).
		TorrentDirMaker: func(string, *metainfo.Info, metainfo.Hash) string { return string(os.PathSeparator) },
		FilePathMaker:   s.layoutFilePathMaker(info, layout, nil),
	})
	return st
}

// statFS stats relocated files: bounded only under the Drive seed roots
// (a hung mount reads as missing), plain for local disks.
func (s *Streamer) statFS() interface {
	Stat(string) (os.FileInfo, error)
} {
	if s.mountFS != nil {
		return s.mountFS
	}
	return boundedfs.DriveMounts
}

// relocatedPieceCompletion is the shared persistent DB when available, else an
// in-memory map (re-verified on each activation).
func (s *Streamer) relocatedPieceCompletion() storage.PieceCompletion {
	if s.dlPieceCompletion != nil {
		return s.dlPieceCompletion
	}
	return storage.NewMapPieceCompletion()
}

// outsideDataDir is true only when path is a real file outside DataDir (statFS:
// on a hung Drive mount it reads as missing).
func (s *Streamer) outsideDataDir(path string) bool {
	if path == "" {
		return false
	}
	if st, err := s.statFS().Stat(path); err != nil || st.IsDir() {
		return false
	}
	absData, _ := filepath.Abs(s.cfg.DataDir)
	abs, _ := filepath.Abs(path)
	// Still under the cache — default storage already handles it.
	return abs != absData && !strings.HasPrefix(abs, absData+string(os.PathSeparator))
}

func defaultDataDirFilePath(dataDir string, o storage.FilePathMakerOpts) string {
	parts := make([]string, 0, len(o.File.BestPath())+2)
	parts = append(parts, strings.TrimPrefix(dataDir, string(os.PathSeparator)))
	if o.Info.BestName() != metainfo.NoName {
		parts = append(parts, o.Info.BestName())
	}
	parts = append(parts, o.File.BestPath()...)
	return filepath.Join(parts...)
}

// SeedTrackerHosts reports whether any of the tracker hosts belongs to a
// configured seed-tracker.
func (s *Streamer) SeedTrackerHosts(hosts []string) bool {
	s.mu.Lock()
	trackers := s.seedTrackers
	s.mu.Unlock()
	for _, h := range hosts {
		if seedHostAllowed(h, trackers) {
			return true
		}
	}
	return false
}

// MatchesSeedTrackerCached reports whether the torrent's CACHED metainfo announce
// matches a configured seed-tracker, without activating the torrent. Used at boot
// to decide which completed downloads to auto-reactivate for seeding. Returns
// false when no metainfo is cached or no seed-trackers are configured.
func (s *Streamer) MatchesSeedTrackerCached(hash metainfo.Hash) bool {
	cached := s.loadCachedMetainfo(hash)
	if cached == nil {
		return false
	}
	var anns []string
	for _, tier := range cached.UpvertedAnnounceList() {
		anns = append(anns, tier...)
	}
	s.mu.Lock()
	trackers := s.seedTrackers
	s.mu.Unlock()
	return matchesSeedTracker(anns, trackers)
}
