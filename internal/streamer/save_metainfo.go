package streamer

import (
	"context"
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
	if err := s.writeCachedMetainfo(h, mi); err != nil {
		return fmt.Errorf("streamer: save metainfo: %w", err)
	}
	if got := s.loadCachedMetainfo(h); got == nil || got.HashInfoBytes() != h {
		return errors.New("streamer: saved metainfo does not read back")
	}
	return nil
}

// writeCachedMetainfo writes h's cached .torrent (tmp + rename, so no reader
// sees half a file). Its free texts are cleaned: the file is served to every
// user, not only to the one it came from.
func (s *Streamer) writeCachedMetainfo(h metainfo.Hash, mi *metainfo.MetaInfo) error {
	f, err := os.CreateTemp(s.metainfoDir, ".tmp-*.torrent")
	if err != nil {
		return err
	}
	err = cleanMetainfo(mi).Write(f)
	if cerr := f.Close(); err == nil {
		err = cerr
	}
	if err == nil {
		err = os.Rename(f.Name(), s.metainfoPath(h))
	}
	if err != nil {
		_ = os.Remove(f.Name())
	}
	return err
}

// CleanCachedMetainfo makes sure h's cached .torrent holds only cleaned texts,
// rewriting one from before they were. Call it before serving the file.
func (s *Streamer) CleanCachedMetainfo(ctx context.Context, h metainfo.Hash) error {
	mi, err := s.loadCachedInTurn(ctx, h)
	if err != nil {
		return err
	}
	if c := cleanMetainfo(mi); c.Comment == mi.Comment && c.CreatedBy == mi.CreatedBy {
		return nil
	}
	return s.writeCachedMetainfo(h, mi)
}
