package streamer

import (
	"path/filepath"
	"strings"

	"github.com/anacrolix/torrent/metainfo"
)

// MetainfoFile is one file of a torrent whose metainfo is cached: its path inside
// the torrent (starting at the torrent's name, as File.Path) and its size.
type MetainfoFile struct {
	Path   string
	Length int64
}

// MetainfoFiles returns the torrent's name and files, by file index, from the
// cached metainfo; false when no (matching) metainfo is cached.
func (s *Streamer) MetainfoFiles(hash metainfo.Hash) (string, []MetainfoFile, bool) {
	mi := s.loadCachedMetainfo(hash)
	if mi == nil || mi.HashInfoBytes() != hash {
		return "", nil, false
	}
	info, err := mi.UnmarshalInfo()
	if err != nil {
		return "", nil, false
	}
	files := info.UpvertedFiles()
	out := make([]MetainfoFile, len(files))
	for i, rel := range infoRelPaths(&info, files) {
		out[i] = MetainfoFile{Path: rel, Length: files[i].Length}
	}
	return info.BestName(), out, true
}

// LiveFiles reports whether the torrent is active and, when it was opened on
// the relocated storage, the paths outside the cache it reads. nil means that
// is not known: an active torrent may then use any of its files.
func (s *Streamer) LiveFiles(hash metainfo.Hash) (active bool, outside map[string]bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	e := s.active[hash]
	if e == nil {
		return false, nil
	}
	if s.relocatedTorrents[hash] == e.t {
		outside = s.relocatedFiles[hash]
	}
	return true, outside
}

// ActiveUses reports whether any active torrent may use the file at path: it
// reads it from outside the cache, or path is in the cache under the torrent's
// name, which different torrents can share.
func (s *Streamer) ActiveUses(path string) bool {
	top := ""
	if rel, err := filepath.Rel(s.cfg.DataDir, path); err == nil && filepath.IsLocal(rel) {
		top, _, _ = strings.Cut(rel, string(filepath.Separator))
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	for hash, e := range s.active {
		if s.relocatedFiles[hash][path] || (top != "" && (e.t.Name() == top || e.t.Name()+".part" == top)) {
			return true
		}
	}
	return false
}
