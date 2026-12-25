package streamer

import (
	"github.com/anacrolix/torrent"
	"github.com/anacrolix/torrent/metainfo"
)

// StartLocalSeed opens only a relocated copy, never a cache fallback. The
// caller persists its scoped request before the new handle becomes active.
func (s *Streamer) StartLocalSeed(hash metainfo.Hash, index int, save func() bool) bool {
	if s.client == nil {
		return false
	}
	cached := s.loadCachedMetainfo(hash)
	if cached == nil || cached.HashInfoBytes() != hash {
		return false
	}
	info, err := cached.UnmarshalInfo()
	if err != nil {
		return false
	}
	layout := s.relocatedLayout(&info, hash)
	if !s.hasLocalSelection(&info, layout, index) {
		return false
	}
	spec := torrent.TorrentSpecFromMetaInfo(cached)
	spec.Trackers = s.seedTiers(spec.Trackers)
	if len(spec.Trackers) == 0 {
		return false
	}
	spec.Storage = s.storageFromLayout(&info, hash, layout)
	s.beginAddWait(hash)
	handle, fresh, err := s.addSpec(spec)
	if err != nil {
		s.endAddWait(hash)
		return false
	}
	// Existing handles may use unrelated storage, e.g. a stream. They must
	// never be replaced or dropped by an attempt to start an on-disk seed.
	if !fresh || !save() {
		if s.endAddWait(hash) && fresh {
			s.dropOrphan(handle)
		}
		return false
	}
	s.markRelocated(hash, handle, layout)
	s.setSeedGate(hash, gateOf(spec.Storage))
	s.PinSeed(hash)
	s.refreshSelection(handle, gateOf(spec.Storage)) // save may have resumed a stopped file
	s.registerTorrent(handle)
	s.endAddWait(hash)
	return true
}

func (s *Streamer) hasLocalSelection(info *metainfo.Info, layout map[int]string, index int) bool {
	files := info.UpvertedFiles()
	if len(files) == 0 || index >= len(files) || (index < 0 && index != -2) {
		return false
	}
	for i, file := range files {
		if index >= 0 && i != index {
			continue
		}
		if !s.outsideDataDir(layout[i]) {
			return false
		}
		stat, err := s.statFS().Stat(layout[i])
		if err != nil || !stat.Mode().IsRegular() || stat.Size() != file.Length {
			return false
		}
	}
	return true
}
