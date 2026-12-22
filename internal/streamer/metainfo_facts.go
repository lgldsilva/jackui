package streamer

import (
	"os"
	"strings"
	"sync"
	"time"

	"github.com/anacrolix/torrent/metainfo"
	infohash_v2 "github.com/anacrolix/torrent/types/infohash-v2"
)

// What the engine writes in the metainfo it rebuilds from a live torrent
// (Torrent.Metainfo). It says nothing about the real author.
const (
	engineComment   = "dynamic metainfo from client"
	engineCreatedBy = "https://github.com/anacrolix/torrent"
)

// maxMetainfoText bounds the free text of a .torrent shown to the user.
const maxMetainfoText = 4096

// metainfoFactsMax bounds the memo: past it, it starts over.
const metainfoFactsMax = 256

// MetainfoFacts is what a torrent's metainfo says about it, for the details
// panel. The zero value of a text or date means unknown.
type MetainfoFacts struct {
	Comment, CreatedBy string
	CreatedAt          time.Time
	Pieces             int
	PieceSize          int64
	Private            bool
	HashV1, HashV2     string // hex; empty when the torrent has no such version
}

type authorship struct {
	comment, createdBy string
	createdAt          int64
}

func authorshipOf(mi *metainfo.MetaInfo) authorship {
	if mi == nil || (mi.Comment == engineComment && mi.CreatedBy == engineCreatedBy) {
		return authorship{}
	}
	return authorship{mi.Comment, mi.CreatedBy, mi.CreationDate}
}

// rememberAuthorship keeps what a .torrent says about its author until
// persistMetainfo writes the cached copy: the engine drops it.
func (s *Streamer) rememberAuthorship(h metainfo.Hash, mi *metainfo.MetaInfo) {
	if a := authorshipOf(mi); a != (authorship{}) {
		s.authors.Store(h, a)
	}
}

// restoreAuthorship replaces the engine's placeholders in mi, rebuilt from a
// live torrent, with what its .torrent said, or with nothing.
func (s *Streamer) restoreAuthorship(h metainfo.Hash, mi *metainfo.MetaInfo) {
	var a authorship
	if v, ok := s.authors.LoadAndDelete(h); ok {
		a, _ = v.(authorship)
	} else {
		a = authorshipOf(s.loadCachedMetainfo(h))
	}
	mi.Comment, mi.CreatedBy, mi.CreationDate = a.comment, a.createdBy, a.createdAt
}

// metainfoFactsMemo spares a details panel that polls from parsing the .torrent
// each time. The zero value is ready.
type metainfoFactsMemo struct {
	mu      sync.Mutex
	entries map[metainfo.Hash]metainfoFactsEntry
}

type metainfoFactsEntry struct {
	size    int64
	modTime time.Time
	facts   MetainfoFacts
}

func (m *metainfoFactsMemo) get(h metainfo.Hash, fi os.FileInfo) (MetainfoFacts, bool) {
	m.mu.Lock()
	defer m.mu.Unlock()
	e, ok := m.entries[h]
	return e.facts, ok && e.size == fi.Size() && e.modTime.Equal(fi.ModTime())
}

func (m *metainfoFactsMemo) put(h metainfo.Hash, fi os.FileInfo, f MetainfoFacts) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.entries == nil || len(m.entries) >= metainfoFactsMax {
		m.entries = make(map[metainfo.Hash]metainfoFactsEntry)
	}
	m.entries[h] = metainfoFactsEntry{fi.Size(), fi.ModTime(), f}
}

// MetainfoFacts reads h's facts from this node's metainfo cache, whether or not
// the torrent is loaded; false when it is not cached.
func (s *Streamer) MetainfoFacts(h metainfo.Hash) (MetainfoFacts, bool) {
	if s.metainfoDir == "" {
		return MetainfoFacts{}, false
	}
	fi, err := os.Stat(s.metainfoPath(h))
	if err != nil {
		return MetainfoFacts{}, false
	}
	if f, ok := s.factsMemo.get(h, fi); ok {
		return f, true
	}
	mi := s.loadCachedMetainfo(h)
	if mi == nil {
		return MetainfoFacts{}, false
	}
	f, ok := factsOf(h, mi)
	if ok {
		s.factsMemo.put(h, fi, f)
	}
	return f, ok
}

func factsOf(h metainfo.Hash, mi *metainfo.MetaInfo) (MetainfoFacts, bool) {
	info, err := mi.UnmarshalInfo()
	if err != nil {
		return MetainfoFacts{}, false
	}
	a := authorshipOf(mi)
	f := MetainfoFacts{
		Comment:   displayText(a.comment, mi),
		CreatedBy: displayText(a.createdBy, mi),
		Pieces:    info.NumPieces(),
		PieceSize: info.PieceLength,
		Private:   info.Private != nil && *info.Private,
	}
	if a.createdAt > 0 {
		f.CreatedAt = time.Unix(a.createdAt, 0).UTC()
	}
	if info.HasV1() {
		f.HashV1 = h.HexString()
	}
	if info.HasV2() {
		v2 := infohash_v2.HashBytes(mi.InfoBytes)
		f.HashV2 = v2.HexString()
	}
	return f, true
}

// displayText bounds a .torrent's free text and masks the announce URLs some
// trackers copy into it.
func displayText(text string, mi *metainfo.MetaInfo) string {
	for _, tr := range append(trackersFromMetainfo(mi), mi.Announce) {
		if tr != "" {
			text = strings.ReplaceAll(text, tr, trackerDisplayName(tr))
		}
	}
	if len(text) > maxMetainfoText {
		text = text[:maxMetainfoText]
	}
	return strings.ToValidUTF8(text, "")
}

// ConnectionLimit is the most peers a torrent connects to at once.
func (s *Streamer) ConnectionLimit() int { return s.cfg.establishedConns() }
