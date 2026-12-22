package streamer

import (
	"bufio"
	"context"
	"os"
	"sync"
	"time"

	"github.com/anacrolix/torrent/metainfo"
	infohash_v2 "github.com/anacrolix/torrent/types/infohash-v2"
	"golang.org/x/sync/singleflight"

	"github.com/lgldsilva/jackui/internal/torrentcap"
)

// What the engine writes in the metainfo it rebuilds from a live torrent
// (Torrent.Metainfo). It says nothing about the real author.
const (
	engineComment   = "dynamic metainfo from client"
	engineCreatedBy = "https://github.com/anacrolix/torrent"
)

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

// authorship is what a .torrent says about its origin, its texts cleaned.
type authorship struct {
	comment, createdBy string
	createdAt          int64
}

func authorshipOf(mi *metainfo.MetaInfo) authorship {
	if mi == nil || (mi.Comment == engineComment && mi.CreatedBy == engineCreatedBy) {
		return authorship{}
	}
	return authorship{cleanText(mi.Comment), cleanText(mi.CreatedBy), mi.CreationDate}
}

// addingAuthor is what the .torrent of one add in progress says of its author.
type addingAuthor struct {
	hash metainfo.Hash
	authorship
}

// rememberAuthorship keeps what a .torrent says about its author until
// persistMetainfo writes the cached copy, as the engine drops it. It returns
// what forgets it again. Each add has its own entry, and none ends another's.
func (s *Streamer) rememberAuthorship(h metainfo.Hash, mi *metainfo.MetaInfo) (forget func()) {
	a := authorshipOf(mi)
	if a == (authorship{}) {
		return func() { /* nothing was remembered */ }
	}
	own := &addingAuthor{h, a}
	s.authors.Store(own, nil)
	return func() { s.authors.Delete(own) }
}

// restoreAuthorship replaces the engine's placeholders in mi, rebuilt from a
// live torrent, with what its .torrent said, or with nothing.
func (s *Streamer) restoreAuthorship(h metainfo.Hash, mi *metainfo.MetaInfo) {
	var a authorship
	s.authors.Range(func(k, _ any) bool {
		if adding, ok := k.(*addingAuthor); ok && adding.hash == h {
			a = adding.authorship
		}
		return a == (authorship{})
	})
	if a == (authorship{}) {
		a = authorshipOf(s.loadCachedMetainfo(h))
	}
	mi.Comment, mi.CreatedBy, mi.CreationDate = a.comment, a.createdBy, a.createdAt
}

// A details panel polls: what its torrent's file says is remembered, and so is
// for factsRetryAfter that the file could not be read. One caller reads for all
// who ask meanwhile, waiting at most factsWait for a slot for large files.
var (
	factsRetryAfter = 30 * time.Second
	factsWait       = 5 * time.Second
)

// metainfoFactsMemo is keyed by torrent; the zero value is ready.
type metainfoFactsMemo struct {
	loads   singleflight.Group
	mu      sync.Mutex
	entries map[metainfo.Hash]metainfoFactsEntry
}

type metainfoFactsEntry struct {
	size    int64
	modTime time.Time
	facts   MetainfoFacts
	ok      bool
	until   time.Time // when a failure is tried again
}

// get returns the entry for that very file, unless it is a failure gone stale.
func (m *metainfoFactsMemo) get(h metainfo.Hash, fi os.FileInfo) (e metainfoFactsEntry, known bool) {
	m.mu.Lock()
	defer m.mu.Unlock()
	e, known = m.entries[h]
	return e, known && e.size == fi.Size() && e.modTime.Equal(fi.ModTime()) && (e.ok || time.Now().Before(e.until))
}

func (m *metainfoFactsMemo) put(h metainfo.Hash, fi os.FileInfo, f MetainfoFacts, ok bool) metainfoFactsEntry {
	e := metainfoFactsEntry{fi.Size(), fi.ModTime(), f, ok, time.Now().Add(factsRetryAfter)}
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.entries == nil || len(m.entries) >= metainfoFactsMax {
		m.entries = make(map[metainfo.Hash]metainfoFactsEntry)
	}
	m.entries[h] = e
	return e
}

// MetainfoFacts reads h's facts from this node's metainfo cache, whether or not
// the torrent is loaded; false when it is not cached or cannot be read now.
func (s *Streamer) MetainfoFacts(h metainfo.Hash) (MetainfoFacts, bool) {
	if s.metainfoDir == "" {
		return MetainfoFacts{}, false
	}
	fi, err := os.Stat(s.metainfoPath(h))
	if err != nil {
		return MetainfoFacts{}, false
	}
	if e, known := s.factsMemo.get(h, fi); known {
		return e.facts, e.ok
	}
	v, _, _ := s.factsMemo.loads.Do(h.HexString(), func() (any, error) {
		if e, known := s.factsMemo.get(h, fi); known {
			return e, nil // read between the look above and this call
		}
		f, ok := s.readFacts(h)
		return s.factsMemo.put(h, fi, f, ok), nil
	})
	e, _ := v.(metainfoFactsEntry)
	return e.facts, e.ok
}

// readFacts parses the cached file, a large one in its turn among all large
// .torrents. No caller's context: the answer is for all of them.
func (s *Streamer) readFacts(h metainfo.Hash) (facts MetainfoFacts, ok bool) {
	file, err := os.Open(s.metainfoPath(h))
	if err != nil {
		return MetainfoFacts{}, false
	}
	defer func() { _ = file.Close() }()
	ctx, cancel := context.WithTimeout(context.Background(), factsWait)
	defer cancel()
	err = parseInTurn(ctx, file, func(mi *metainfo.MetaInfo) error {
		facts, ok = factsOf(h, mi)
		return nil
	})
	return facts, ok && err == nil
}

// parseInTurn parses a .torrent through the gate for large files, which stays
// taken until use returns: decoding the info costs more than reading the file.
func parseInTurn(ctx context.Context, f *os.File, use func(*metainfo.MetaInfo) error) error {
	fi, err := f.Stat()
	if err != nil {
		return err
	}
	release, err := torrentcap.AcquireLarge(ctx, fi.Size())
	if err != nil {
		return err
	}
	defer release()
	mi, err := metainfo.Load(bufio.NewReader(f))
	if err != nil {
		return err
	}
	return use(mi)
}

func factsOf(h metainfo.Hash, mi *metainfo.MetaInfo) (MetainfoFacts, bool) {
	info, err := mi.UnmarshalInfo()
	if err != nil {
		return MetainfoFacts{}, false
	}
	a := authorshipOf(mi)
	f := MetainfoFacts{
		Comment:   a.comment,
		CreatedBy: a.createdBy,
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

// ConnectionLimit is the most peers a torrent connects to at once.
func (s *Streamer) ConnectionLimit() int { return s.cfg.establishedConns() }
