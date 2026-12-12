package streamer

import (
	"errors"
	"fmt"
	"os"

	"github.com/anacrolix/torrent/metainfo"
)

func hasTrackers(mi *metainfo.MetaInfo) bool {
	return mi.Announce != "" || len(mi.AnnounceList) > 0
}

// SaveMetainfo persists mi in the metainfo cache (tmp + rename) and reads it
// back, so a caller that relies on the cache (a whole-torrent download of a
// private torrent, a direct Drive publication) knows it is really there.
// An entry already cached for that infohash with trackers is kept, never
// replaced:
// another source's .torrent must not swap the trackers (or passkey) a
// torrent already on the node re-seeds with. Unlike ImportTorrentBytes,
// every failure is returned.
func (s *Streamer) SaveMetainfo(mi *metainfo.MetaInfo) error {
	if mi == nil {
		return errors.New("streamer: nil metainfo")
	}
	if s.metainfoDir == "" {
		return errors.New("streamer: no metainfo cache directory")
	}
	h := mi.HashInfoBytes()
	if got := s.loadCachedMetainfo(h); got != nil && got.HashInfoBytes() == h && hasTrackers(got) {
		return nil // keep it: an entry without trackers (a bare magnet add) is replaced
	}
	f, err := os.CreateTemp(s.metainfoDir, ".tmp-*.torrent")
	if err != nil {
		return fmt.Errorf("streamer: save metainfo: %w", err)
	}
	werr := mi.Write(f)
	if cerr := f.Close(); werr == nil {
		werr = cerr
	}
	if werr == nil {
		werr = os.Rename(f.Name(), s.metainfoPath(h))
	}
	if werr != nil {
		_ = os.Remove(f.Name())
		return fmt.Errorf("streamer: save metainfo: %w", werr)
	}
	if got := s.loadCachedMetainfo(h); got == nil || got.HashInfoBytes() != h {
		return errors.New("streamer: saved metainfo does not read back")
	}
	return nil
}
