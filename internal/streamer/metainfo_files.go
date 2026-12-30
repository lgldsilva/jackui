package streamer

import (
	"path/filepath"
	"strings"
	"time"

	"github.com/anacrolix/torrent"
	"github.com/anacrolix/torrent/metainfo"
)

// MetainfoFile is one file of a torrent whose metainfo is cached: its path inside
// the torrent (starting at the torrent's name, as File.Path), its size, and where
// it starts in the torrent's data.
type MetainfoFile struct {
	Path           string
	Length, Offset int64
	Pad            bool // zeros that only align the next file: never written to disk
}

// MetainfoLayout is what a torrent's metainfo says about its data.
type MetainfoLayout struct {
	Name        string
	Files       []MetainfoFile // by file index
	Length      int64
	PieceLength int64
	Pieces      []byte // SHA-1 of every piece, one after the other; nil when it has none (v2 only)
}

// MetainfoLayout returns the torrent's layout from the cached metainfo; false when
// no (matching) metainfo is cached.
func (s *Streamer) MetainfoLayout(hash metainfo.Hash) (MetainfoLayout, bool) {
	mi := s.loadCachedMetainfo(hash)
	if mi == nil || mi.HashInfoBytes() != hash {
		return MetainfoLayout{}, false
	}
	info, err := mi.UnmarshalInfo()
	if err != nil {
		return MetainfoLayout{}, false
	}
	files := info.UpvertedFiles()
	out := MetainfoLayout{Name: info.BestName(), Files: make([]MetainfoFile, len(files)), PieceLength: info.PieceLength}
	for i, rel := range infoRelPaths(&info, files) {
		out.Files[i] = MetainfoFile{Path: rel, Length: files[i].Length, Offset: out.Length, Pad: strings.Contains(files[i].Attr, "p")}
		out.Length += files[i].Length
	}
	if info.HasV1() {
		out.Pieces = info.Pieces
	}
	return out, true
}

// CompletedPieces returns the pieces of the torrent the engine recorded as
// verified: in the client while it is there, and in the record of the downloads
// written to their destination. nil when there is no record of any.
func (s *Streamer) CompletedPieces(hash metainfo.Hash, pieces int) []bool {
	out, any := make([]bool, pieces), false
	if s.client != nil {
		if t, ok := s.client.Torrent(hash); ok && t.Info() != nil && t.NumPieces() == pieces {
			for i := range out {
				out[i] = t.PieceState(i).Complete
				any = any || out[i]
			}
		}
	}
	if s.dlPieceCompletion != nil {
		for i := range out {
			c, err := s.dlPieceCompletion.Get(metainfo.PieceKey{InfoHash: hash, Index: i})
			out[i] = out[i] || (err == nil && c.Ok && c.Complete)
			any = any || out[i]
		}
	}
	if !any {
		return nil
	}
	return out
}

// HoldAdds keeps torrents from being opened until release is called, so that what
// LiveFiles and ActiveUses answer stays true. Hold it briefly. ok is false, and
// nothing is held, when the ones being opened take longer than wait.
func (s *Streamer) HoldAdds(wait time.Duration) (release func(), ok bool) {
	// Polled: a pending Lock could not be withdrawn, and would block every add.
	for end := time.Now().Add(wait); !s.addGate.TryLock(); time.Sleep(5 * time.Millisecond) {
		if time.Now().After(end) {
			return nil, false
		}
	}
	return s.addGate.Unlock, true
}

// LiveFiles reports whether the torrent is active and, when it was opened on
// the relocated storage, the paths outside the cache it reads. nil means that
// is not known: an active torrent may then use any of its files.
func (s *Streamer) LiveFiles(hash metainfo.Hash) (active bool, outside map[string]bool) {
	opening := s.inClient(hash)
	s.mu.Lock()
	defer s.mu.Unlock()
	e := s.active[hash]
	if e == nil {
		return opening, nil
	}
	if s.relocatedTorrents[hash] == e.t {
		outside = s.relocatedFiles[hash]
	}
	return true, outside
}

// ActiveUses reports whether any torrent of the client, active or still being opened, may use the file at path: it
// reads it from outside the cache, it writes or verifies it straight in its
// destination (which no download row tells before the check is over), or path is
// in the cache under the torrent's name, which different torrents can share.
func (s *Streamer) ActiveUses(path string) bool {
	top := ""
	if rel, err := filepath.Rel(s.cfg.DataDir, path); err == nil && filepath.IsLocal(rel) {
		top, _, _ = strings.Cut(rel, string(filepath.Separator))
	}
	if top != "" && s.nameInClient(top) {
		return true
	}
	s.mu.Lock()
	handles := s.clientTorrents()
	for hash, e := range s.active {
		if s.relocatedFiles[hash][path] || (top != "" && (e.t.Name() == top || e.t.Name()+".part" == top)) {
			s.mu.Unlock()
			return true
		}
		handles = append(handles, e.t)
	}
	s.mu.Unlock()
	for _, t := range handles {
		if src, ok := s.sources.get(t); ok && src.uses(t.Info(), path) {
			return true
		}
	}
	return false
}

func (h handleSource) uses(info *metainfo.Info, path string) bool {
	for _, p := range h.layout {
		if p == path {
			return true
		}
	}
	return h.root != nil && h.root.holds(info, path)
}

// MayOpen reports whether a torrent whose files are not known yet could turn out to
// have the one at path, being headed for the folder it is in. That ends with the wait
// for the metadata, found or not. Ask before ActiveUses, which knows them afterwards.
func (s *Streamer) MayOpen(path string) bool {
	for _, t := range s.clientTorrents() {
		if t.Info() != nil {
			continue
		}
		src, ok := s.sources.get(t)
		switch {
		case !ok || src.layout != nil:
		case src.root == nil:
			if insideDir(path, s.cfg.DataDir) {
				return true
			}
		case insideDir(filepath.Dir(path), src.root.dir): // it makes a folder there
			return true
		}
	}
	return false
}

func (s *Streamer) clientTorrents() []*torrent.Torrent {
	if s.client == nil {
		return nil
	}
	return s.client.Torrents()
}

// inClient reports whether the client has the torrent, which it does from before it
// is registered as active.
func (s *Streamer) inClient(hash metainfo.Hash) bool {
	if s.client == nil {
		return false
	}
	_, ok := s.client.Torrent(hash)
	return ok
}

func (s *Streamer) nameInClient(top string) bool {
	for _, t := range s.clientTorrents() {
		if name := t.Name(); name == top || name+".part" == top {
			return true
		}
	}
	return false
}
