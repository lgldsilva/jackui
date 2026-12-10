package streamer

import (
	"strings"

	"github.com/anacrolix/torrent/metainfo"
)

// CachedFilePaths returns every file's torrent-relative path (File.Path()
// shape, like FileRelPath) from the persisted metadata cache, falling back to
// the cached .torrent, without activating the torrent. nil when neither knows
// it. One lookup for the whole list: a pack has hundreds of files.
func (s *Streamer) CachedFilePaths(h metainfo.Hash) []string {
	if s == nil {
		return nil
	}
	dbc, cancel := dbCtx()
	cm := s.cache.Get(dbc, h.HexString())
	cancel()
	if cm != nil && len(cm.Files) > 0 {
		out := make([]string, 0, len(cm.Files))
		for _, f := range cm.Files {
			out = append(out, f.Path)
		}
		return out
	}
	mi := s.loadCachedMetainfo(h)
	if mi == nil {
		return nil
	}
	info, err := mi.UnmarshalInfo()
	if err != nil {
		return nil
	}
	files := info.UpvertedFiles()
	out := make([]string, 0, len(files))
	for _, f := range files {
		out = append(out, strings.Join(append([]string{info.BestName()}, f.BestPath()...), "/"))
	}
	return out
}
