package streamer

import (
	"path/filepath"

	"github.com/anacrolix/torrent"
	"github.com/anacrolix/torrent/metainfo"
)

// PinSeed marks a torrent as one that must keep seeding whatever its
// trackers: the idle GC and the viewer-grace drop treat it like a
// seed-tracker torrent. Used for completed downloads the user explicitly
// keeps seeding (downloads.keep_seeding, e.g. a copy published to Drive).
// Idempotent; in memory only — the owner re-pins at boot.
func (s *Streamer) PinSeed(hash metainfo.Hash) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.pinnedSeeds == nil {
		s.pinnedSeeds = make(map[metainfo.Hash]struct{})
	}
	s.pinnedSeeds[hash] = struct{}{}
}

// UnpinSeed undoes PinSeed. Idempotent.
func (s *Streamer) UnpinSeed(hash metainfo.Hash) {
	s.mu.Lock()
	delete(s.pinnedSeeds, hash)
	s.mu.Unlock()
}

// IsSeedPinned reports whether PinSeed holds the torrent.
func (s *Streamer) IsSeedPinned(hash metainfo.Hash) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	_, ok := s.pinnedSeeds[hash]
	return ok
}

// markRelocated records where t (hash's handle) was opened on the relocated
// seed storage (addCachedMetainfo).
func (s *Streamer) markRelocated(hash metainfo.Hash, t *torrent.Torrent, layout map[int]string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if layout == nil {
		delete(s.relocatedTorrents, hash)
		delete(s.relocatedFiles, hash)
		delete(s.relocatedLayouts, hash)
		return
	}
	if s.relocatedTorrents == nil {
		s.relocatedTorrents = make(map[metainfo.Hash]*torrent.Torrent)
		s.relocatedFiles = make(map[metainfo.Hash]map[string]bool)
		s.relocatedLayouts = make(map[metainfo.Hash]map[int]string)
	}
	s.relocatedTorrents[hash] = t
	s.relocatedLayouts[hash] = layout
	files := make(map[string]bool, len(layout))
	for _, p := range layout {
		files[filepath.Clean(p)] = true
	}
	s.relocatedFiles[hash] = files
}

// forgetRelocatedLocked releases a dropped handle (caller holds s.mu).
func (s *Streamer) forgetRelocatedLocked(hash metainfo.Hash) {
	delete(s.relocatedTorrents, hash)
	delete(s.relocatedFiles, hash)
	delete(s.relocatedLayouts, hash)
	delete(s.seedGates, hash)
	s.refusals.forget(hash)
	s.sources.forget(hash)
}

// IsRelocated reports whether the torrent is active AND its current handle
// reads its files from outside DataDir (relocatedStorage): a kept seed whose
// copy was missing at activation runs on the cache storage and reports false.
func (s *Streamer) IsRelocated(hash metainfo.Hash) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	e := s.active[hash]
	return e != nil && e.t != nil && s.relocatedTorrents[hash] == e.t
}

// CachedFileLengths is the length of every file in the torrent's cached
// metainfo, by file index; false when no (readable) metainfo is cached.
func (s *Streamer) CachedFileLengths(hash metainfo.Hash) ([]int64, bool) {
	mi := s.loadCachedMetainfo(hash)
	if mi == nil {
		return nil, false
	}
	info, err := mi.UnmarshalInfo()
	if err != nil {
		return nil, false
	}
	files := info.UpvertedFiles()
	lengths := make([]int64, len(files))
	for i, f := range files {
		lengths[i] = f.Length
	}
	return lengths, true
}
