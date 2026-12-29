package streamer

import (
	"context"
	"errors"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/anacrolix/torrent/metainfo"
)

// ErrSourceMismatch: the indexer link resolved to a different torrent than
// the info_hash the caller holds, so it must not replace the stored source.
var ErrSourceMismatch = errors.New("streamer: source resolves to another torrent")

// IsHTTPSource reports whether src is an http(s) link (an indexer .torrent
// URL) rather than a magnet.
func IsHTTPSource(src string) bool {
	low := strings.ToLower(cleanSource(src))
	return strings.HasPrefix(low, "http://") || strings.HasPrefix(low, "https://")
}

// PortableSource returns a source any node can play for src: a magnet with the
// info_hash, the name and the tracker list src itself answers with (passkeys
// included). An indexer link is node-local — a favorite saved on the edge keeps
// the edge's Jackett address, which the homelab can't resolve — and expires,
// while a bare info_hash magnet leans on the DHT, which private torrents don't
// use. A magnet comes back unchanged.
//
// The trackers come from src only: the live torrent and the metainfo cache are
// shared, so theirs may carry the passkey of another account. When src does not
// answer (any more), what this node holds is used only if everybody may see it.
// wantHash, when it is a valid 40-hex hash, must match the resolved torrent.
func (s *Streamer) PortableSource(ctx context.Context, src, wantHash string) (string, error) {
	src = cleanSource(src)
	if !IsHTTPSource(src) {
		return src, nil
	}
	want, hasWant := parseHex40(wantHash)
	magnet, ok := s.links.get(src)
	if !ok {
		got, err := s.fetchTorrentURL(ctx, src)
		if err != nil {
			if m, ok := s.publicMagnet(want); hasWant && ok {
				return m, nil
			}
			return "", err
		}
		magnet = got.portable()
	}
	return portableFromCapturedMagnet(magnet, want, hasWant)
}

// portable is the magnet of what the link answered.
func (f fetchedTorrent) portable() string {
	if f.magnet != "" {
		return f.magnet
	}
	return magnetFromMetainfo(f.mi.HashInfoBytes(), "", f.mi)
}

// publicMagnet is the magnet of a torrent this node holds, only when each of its
// trackers is a well-known public one: any other may be somebody's own.
func (s *Streamer) publicMagnet(h metainfo.Hash) (string, bool) {
	mi := s.loadCachedMetainfo(h)
	if mi == nil {
		return "", false
	}
	shared := sharedTrackers(mi)
	for _, tier := range mi.UpvertedAnnounceList() {
		for _, tr := range tier {
			if !slices.Contains(shared, tr) {
				return "", false
			}
		}
	}
	return magnetFromMetainfo(h, "", mi), len(shared) > 0
}

const (
	linkMagnetTTL = 10 * time.Minute
	linkMagnetMax = 64
)

// linkMagnets remembers what the links fetched lately answered, so that the
// source of a torrent just added from a link needs no second fetch. The key is
// the link: only who holds it gets the answer. The zero value is ready.
type linkMagnets struct {
	mu   sync.Mutex
	held map[string]linkMagnet
}

type linkMagnet struct {
	magnet string
	at     time.Time
}

func (l *linkMagnets) put(link, magnet string) {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.held == nil || len(l.held) >= linkMagnetMax {
		l.held = map[string]linkMagnet{}
	}
	l.held[link] = linkMagnet{magnet, time.Now()}
}

func (l *linkMagnets) get(link string) (string, bool) {
	l.mu.Lock()
	defer l.mu.Unlock()
	m, ok := l.held[link]
	return m.magnet, ok && time.Since(m.at) < linkMagnetTTL
}

func portableFromCapturedMagnet(magnet string, want metainfo.Hash, hasWant bool) (string, error) {
	m, err := metainfo.ParseMagnetUri(magnet)
	if err != nil || m.InfoHash.IsZero() {
		return "", errNotMagnet
	}
	if hasWant && m.InfoHash != want {
		return "", ErrSourceMismatch
	}
	return magnet, nil
}

// magnetFromMetainfo is a magnet with the info_hash, a display name (name, or
// the info dictionary's when empty) and the full announce list.
func magnetFromMetainfo(h metainfo.Hash, name string, mi *metainfo.MetaInfo) string {
	if name == "" && len(mi.InfoBytes) > 0 {
		if info, err := mi.UnmarshalInfo(); err == nil {
			name = info.BestName()
		}
	}
	m := metainfo.Magnet{InfoHash: h, DisplayName: name}
	for _, tier := range mi.UpvertedAnnounceList() {
		m.Trackers = append(m.Trackers, tier...)
	}
	return m.String()
}

func parseHex40(s string) (metainfo.Hash, bool) {
	s = strings.ToLower(strings.TrimSpace(s))
	if len(s) != 40 {
		return metainfo.Hash{}, false
	}
	var h metainfo.Hash
	if err := h.FromHexString(s); err != nil {
		return metainfo.Hash{}, false
	}
	return h, true
}
