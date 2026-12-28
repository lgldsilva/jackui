package streamer

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"slices"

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
	f, err := s.writeCleanTemp(mi)
	if err != nil {
		return err
	}
	if err = f.Close(); err == nil {
		err = os.Rename(f.Name(), s.metainfoPath(h))
	}
	if err != nil {
		_ = os.Remove(f.Name())
	}
	return err
}

// writeCleanTemp writes mi, its texts cleaned, to a new file beside the cached
// ones and leaves it open.
func (s *Streamer) writeCleanTemp(mi *metainfo.MetaInfo) (*os.File, error) {
	f, err := os.CreateTemp(s.metainfoDir, ".tmp-*.torrent")
	if err != nil {
		return nil, err
	}
	if err := cleanMetainfo(mi).Write(f); err != nil {
		_ = f.Close()
		_ = os.Remove(f.Name())
		return nil, err
	}
	return f, nil
}

// OpenCleanMetainfo opens h's cached .torrent for serving. One from before the
// texts were cleaned is answered with a cleaned copy that nobody else sees: the
// cached file, which an add may be replacing right now, is not touched.
func (s *Streamer) OpenCleanMetainfo(ctx context.Context, h metainfo.Hash) (*os.File, error) {
	return s.openMetainfo(ctx, h, func(mi *metainfo.MetaInfo) *metainfo.MetaInfo { return mi })
}

// OpenMetainfoWithTrackers is OpenCleanMetainfo for a caller who may not see
// what is cached: the cache is shared, and an announce, a web seed or a comment
// may carry the passkey of whoever added the torrent, in a form nobody can
// recognise. The copy has the caller's own trackers and, unless the torrent is
// private, the well-known public ones among the cached.
func (s *Streamer) OpenMetainfoWithTrackers(ctx context.Context, h metainfo.Hash, trackers []string) (*os.File, error) {
	return s.openMetainfo(ctx, h, func(mi *metainfo.MetaInfo) *metainfo.MetaInfo {
		out := metainfo.MetaInfo{InfoBytes: mi.InfoBytes, PieceLayers: provenLayers(mi)}
		for _, tr := range append(slices.Clone(trackers), sharedTrackers(mi)...) {
			if !slices.ContainsFunc(out.AnnounceList, func(tier []string) bool { return tier[0] == tr }) {
				out.AnnounceList = append(out.AnnounceList, []string{tr})
			}
		}
		if len(out.AnnounceList) > 0 {
			out.Announce = out.AnnounceList[0][0]
		}
		return &out
	})
}

// sharedTrackers is the trackers of a cached torrent that anyone may see: none
// for a private one, else the public ones JackUI itself knows. No other URL is
// known to be the same for everybody.
func sharedTrackers(mi *metainfo.MetaInfo) (shared []string) {
	cached := append([][]string{{mi.Announce}}, mi.AnnounceList...)
	if privateInfoBytes(mi.InfoBytes) || protectedAnnounces(cached) {
		return nil
	}
	for _, tr := range slices.Concat(cached...) {
		if slices.ContainsFunc(publicTrackers, func(tier []string) bool { return slices.Contains(tier, tr) }) {
			shared = append(shared, tr)
		}
	}
	return shared
}

// provenLayers is the piece layers (BitTorrent v2) that the info itself vouches
// for, nil when it does not: any other entry is free text.
func provenLayers(mi *metainfo.MetaInfo) map[string]string {
	if len(mi.PieceLayers) == 0 {
		return nil
	}
	info, err := mi.UnmarshalInfo()
	if err != nil || metainfo.ValidatePieceLayers(mi.PieceLayers, &info.FileTree, info.PieceLength) != nil {
		return nil
	}
	proven := map[string]string{}
	info.FileTree.Walk(nil, func(_ []string, f *metainfo.FileTree) {
		if f.IsDir() {
			return
		}
		if root := f.PiecesRootAsByteArray(); root.Ok {
			if layer, ok := mi.PieceLayers[string(root.Value[:])]; ok {
				proven[string(root.Value[:])] = layer
			}
		}
	})
	return proven
}

// openMetainfo serves h's cached file itself when edit and the cleaning leave
// it alone, a private copy otherwise.
func (s *Streamer) openMetainfo(ctx context.Context, h metainfo.Hash, edit func(*metainfo.MetaInfo) *metainfo.MetaInfo) (*os.File, error) {
	cached, err := os.Open(s.metainfoPath(h))
	if err != nil {
		return nil, err
	}
	serve := cached
	err = parseInTurn(ctx, cached, func(mi *metainfo.MetaInfo) error {
		out := edit(mi)
		if c := cleanMetainfo(out); out == mi && c.Comment == mi.Comment && c.CreatedBy == mi.CreatedBy {
			return nil
		}
		copied, err := s.writeCleanTemp(out)
		if err != nil {
			return err
		}
		_ = cached.Close()
		serve = copied
		return os.Remove(copied.Name()) // it lives as long as it is open
	})
	if err == nil {
		_, err = serve.Seek(0, io.SeekStart)
	}
	if err != nil {
		_ = serve.Close()
		return nil, err
	}
	return serve, nil
}
