package streamer

import (
	"context"
	"errors"
	"strings"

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
// info_hash, the name and the torrent's own tracker list (passkeys included,
// as the .torrent had them). An indexer link is node-local — a favorite saved
// on the edge keeps the edge's Jackett address, which the homelab can't
// resolve — and expires, while a bare info_hash magnet leans on the DHT, which
// private torrents don't use. A magnet comes back unchanged.
//
// The cheapest answer wins: the live torrent, then this node's metainfo cache,
// and only then a fetch of the link (through the same SSRF guard as Add).
// wantHash, when it is a valid 40-hex hash, must match the resolved torrent.
func (s *Streamer) PortableSource(ctx context.Context, src, wantHash string) (string, error) {
	src = cleanSource(src)
	if !IsHTTPSource(src) {
		return src, nil
	}
	want, hasWant := parseHex40(wantHash)
	if hasWant {
		if m, ok := s.localPortableMagnet(want); ok {
			return m, nil
		}
	}
	got, err := s.fetchTorrentURL(ctx, src)
	if err != nil {
		return "", err
	}
	if got.magnet != "" {
		return portableFromCapturedMagnet(got.magnet, want, hasWant)
	}
	h := got.mi.HashInfoBytes()
	if hasWant && h != want {
		return "", ErrSourceMismatch
	}
	return magnetFromMetainfo(h, "", got.mi), nil
}

// localPortableMagnet builds the magnet from what this node already holds.
func (s *Streamer) localPortableMagnet(h metainfo.Hash) (string, bool) {
	if e := s.activeEntry(h); e != nil && e.t != nil {
		return magnetFromTorrent(e.t), true
	}
	if mi := s.loadCachedMetainfo(h); mi != nil {
		return magnetFromMetainfo(h, "", mi), true
	}
	return "", false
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
