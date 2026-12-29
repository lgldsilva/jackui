package downloadpurge

import (
	"path/filepath"
	"strings"

	"github.com/lgldsilva/jackui/internal/contentid"
	"github.com/lgldsilva/jackui/internal/downloads"
	"github.com/lgldsilva/jackui/internal/streamer"
)

const partSuffix = ".part"

// dataFile is one file that may be a removed row's.
type dataFile struct {
	path   string
	hash   string // lower case
	index  int    // in the torrent; negative when not known
	size   int64  // expected; negative when not known
	cached bool   // where the piece cache keeps it
	part   bool   // the name it has until verified, and size is the most it can have
	// recorded: its folder is one the worker or the cache wrote this torrent in.
	recorded bool
	home     string // the torrent's own folder, if any: see proven
}

// folder is one that may hold a torrent's files.
type folder struct {
	path     string
	recorded bool
}

// torrentMeta is what the cached metainfo says about a torrent's files.
type torrentMeta struct {
	hash, name string
	files      []streamer.MetainfoFile
	layout     streamer.MetainfoLayout
	names      map[int]map[string]bool // namesOf, by index
	spans      []contentid.Span
}

// metainfo returns d's torrent, nil when its metainfo is not cached.
func (r *dataRefs) metainfo(d downloads.Download) *torrentMeta { return r.metainfoOf(d.InfoHash) }

func (r *dataRefs) metainfoOf(infoHash string) *torrentMeta {
	key := strings.ToLower(infoHash)
	if m, ok := r.metas[key]; ok {
		return m
	}
	r.metas[key] = nil
	hash, err := hashOf(downloads.Download{InfoHash: key})
	if err != nil || r.p.streamer == nil {
		return nil
	}
	layout, ok := r.p.streamer.MetainfoLayout(hash)
	if !ok {
		return nil
	}
	r.metas[key] = &torrentMeta{hash: key, name: layout.Name, files: layout.Files, layout: layout, names: map[int]map[string]bool{}}
	return r.metas[key]
}

// resolve is the index of a row with this one: a torrent of one file has no other.
func (m *torrentMeta) resolve(index int) int {
	switch {
	case m != nil && len(m.files) == 1:
		return 0
	case m != nil && index >= len(m.files):
		return downloads.FileIndexAuto
	}
	return index
}

// namesOf is every path the files of a row with this index can have below the
// torrent's folder; nil when that is not known.
func (m *torrentMeta) namesOf(index int) map[string]bool {
	if m == nil || index >= len(m.files) {
		return nil
	}
	index = max(index, -1)
	if names, ok := m.names[index]; ok {
		return names
	}
	names := map[string]bool{}
	for i := range m.files {
		if index >= 0 && i != index {
			continue
		}
		for _, p := range m.pathsIn("/", i) {
			names[strings.TrimPrefix(p, "/")] = true
		}
	}
	m.names[index] = names
	return names
}

// sizeOf is the size of the one file a finished row names, -1 when not known.
func (m *torrentMeta) sizeOf(d downloads.Download) int64 {
	switch {
	case m != nil && d.FileIndex >= 0 && d.FileIndex < len(m.files):
		return m.files[d.FileIndex].Length
	case m != nil && len(m.files) == 1:
		return m.files[0].Length
	case d.FileSize > 0:
		return d.FileSize
	}
	return -1
}

// pathsIn returns where file i can be below folder: at its path in the torrent,
// or flat, as a download of single files leaves it.
func (m *torrentMeta) pathsIn(folder string, i int) []string {
	p, err := downloads.TorrentFilePath(folder, m.name, m.files[i].Path)
	if err != nil {
		return nil // it would leave the folder: the worker never wrote it
	}
	if flat := filepath.Join(folder, filepath.Base(p)); flat != p {
		return []string{p, flat}
	}
	return []string{p}
}

// filesIn lists the files a row with this index can have below folder.
func (m *torrentMeta) filesIn(in folder, index int) (out []dataFile) {
	if in.path == "" {
		return nil
	}
	for i := range m.files {
		if m.files[i].Pad || (index != downloads.FileIndexWholeTorrent && i != index) {
			continue
		}
		paths := m.pathsIn(in.path, i)
		if index < 0 {
			paths = paths[:min(1, len(paths))] // a whole torrent keeps its tree
		}
		for _, p := range paths {
			out = withPart(out, dataFile{path: p, hash: m.hash, index: i, size: m.files[i].Length, recorded: in.recorded, home: in.path})
		}
	}
	return out
}

// cachedFiles is filesIn for the piece cache, which keeps the torrent's own
// layout. Hidden names at its top are the streamer's state.
func (m *torrentMeta) cachedFiles(dataDir string, index int) (out []dataFile) {
	for i, f := range m.files {
		if f.Pad || (index != downloads.FileIndexWholeTorrent && i != index) || !filepath.IsLocal(f.Path) || strings.HasPrefix(f.Path, ".") {
			continue
		}
		out = withPart(out, dataFile{path: filepath.Join(dataDir, f.Path), hash: m.hash, index: i, size: f.Length,
			cached: true, recorded: true, home: filepath.Join(dataDir, m.name)})
	}
	return out
}

// withPart appends f and the name it has until all its pieces are verified.
func withPart(out []dataFile, f dataFile) []dataFile {
	part := f
	part.path, part.part = f.path+partSuffix, true
	return append(out, f, part)
}

// neighbourParts lists the stubs of files nobody asked for: a piece shared with
// a wanted file is written to both. They go with the torrent's last row, once
// per destination.
func (r *dataRefs) neighbourParts(d downloads.Download, meta *torrentMeta) (out []dataFile) {
	if meta == nil || d.IsWholeTorrent() || d.CompletionDest == "" || r.hashes[meta.hash] || r.swept[d.CompletionDest] {
		return nil
	}
	r.swept[d.CompletionDest] = true
	for _, f := range meta.filesIn(folder{filepath.Clean(d.CompletionDest), true}, downloads.FileIndexWholeTorrent) {
		if f.part {
			out = append(out, f)
		}
	}
	return out
}
