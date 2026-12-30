package streamer

import (
	"github.com/anacrolix/torrent"
	"github.com/anacrolix/torrent/metainfo"
)

// SourceState says what is known about where an active torrent reads a file.
type SourceState int

const (
	SourceInactive SourceState = iota // the torrent is not active here
	SourceCache                       // the node's own piece cache or download folder
	SourceDisk                        // a finished file elsewhere on this node (Source.Path)
	SourceUnknown                     // active, but nothing recorded its storage
)

// Source is where an active torrent reads one of its files.
type Source struct {
	State SourceState
	Path  string // set for SourceDisk only
}

// SourcePath tells where the active handle of a torrent reads file index.
func (s *Streamer) SourcePath(hash metainfo.Hash, index int) Source {
	src, info := s.handleSourceOf(hash)
	if src.State != SourceDisk {
		return src.Source
	}
	if index < 0 || index >= len(info.UpvertedFiles()) || src.layout[index] == "" {
		return Source{State: SourceCache}
	}
	return Source{State: SourceDisk, Path: src.layout[index]}
}

// SourcePaths lists every finished file the active handle reads outside the
// piece cache; ok is false when nothing recorded its storage.
func (s *Streamer) SourcePaths(hash metainfo.Hash) (paths []string, ok bool) {
	src, _ := s.handleSourceOf(hash)
	for _, p := range src.layout {
		if p != "" {
			paths = append(paths, p)
		}
	}
	return paths, src.State != SourceUnknown
}

type activeSource struct {
	Source
	layout map[int]string // read-only: the storage shares it
}

// ActiveTorrent returns the registered handle without touching lastAccess.
// Client-only handles, including private replacements, are never public.
func (s *Streamer) ActiveTorrent(hash metainfo.Hash) *torrent.Torrent {
	return s.activeHandle(hash)
}

// registerOpen can replace the handle of an existing entry under s.mu.
func (s *Streamer) activeHandle(hash metainfo.Hash) *torrent.Torrent {
	if s == nil {
		return nil
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if e := s.active[hash]; e != nil {
		return e.t
	}
	return nil
}

func (s *Streamer) handleSourceOf(hash metainfo.Hash) (activeSource, *metainfo.Info) {
	t := s.activeHandle(hash)
	if t == nil || t.Info() == nil {
		return activeSource{}, nil
	}
	src, ok := s.sources.get(t)
	switch {
	case !ok:
		return activeSource{Source: Source{State: SourceUnknown}}, nil
	case src.layout == nil:
		return activeSource{Source: Source{State: SourceCache}}, nil
	}
	return activeSource{Source: Source{State: SourceDisk}, layout: src.layout}, t.Info()
}
