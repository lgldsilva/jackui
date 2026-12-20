package streamer

import "context"

// AddFromCache reuses active or persisted metadata without falling back to
// magnet resolution. Consume the same cached document we checked: a separate
// presence check followed by Add could race eviction and start a swarm lookup.
func (s *Streamer) AddFromCache(ctx context.Context, infoHash string) (*TorrentInfo, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	h, ok := parseHex40(infoHash)
	if !ok || h.IsZero() {
		return nil, errTorrentGone
	}
	if info, err := s.Get(h); err == nil {
		return info, nil
	}
	mi := s.loadCachedMetainfo(h)
	if mi == nil {
		return nil, errTorrentGone
	}
	if mi.HashInfoBytes() != h {
		return nil, ErrSourceMismatch
	}
	// The cached add path expects a valid info dictionary.
	if _, err := mi.UnmarshalInfo(); err != nil {
		return nil, err
	}
	return s.AddMetainfo(ctx, mi)
}
