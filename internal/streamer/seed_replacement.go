package streamer

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"

	"github.com/anacrolix/torrent/metainfo"

	"github.com/lgldsilva/jackui/internal/torrentcap"
)

// Why a .torrent cannot replace the one a seed runs with. The texts reach the
// user: they never carry a tracker URL, which holds a passkey.
var (
	ErrReplacementNoOriginal = errors.New("the original .torrent is not on this server")
	ErrReplacementMismatch   = errors.New("this .torrent does not describe the same files")
	ErrReplacementTracker    = errors.New("this .torrent has none of the seed trackers in the settings")
	ErrReplacementActive     = errors.New("the new torrent is already open on this server; remove it first")
)

// replacementDir holds the replacements, <old hash>.<owner>.torrent. They carry
// their owner's passkey, so they stay out of the shared .metainfo cache, and the
// leading dot keeps the cache cleaning away.
const replacementDir = ".seed-replacements"

type replacement struct {
	owner int64
	path  string
	// saved tells a file from the one that takes its place.
	saved int64
}

func (r replacement) load(ctx context.Context) (*metainfo.MetaInfo, error) {
	f, err := os.Open(r.path)
	if err != nil {
		return nil, err
	}
	defer func() { _ = f.Close() }()
	return torrentcap.Load(ctx, f)
}

// replacements lists the saved ones by the hash they stand for: one per owner.
func (s *Streamer) replacements() map[metainfo.Hash][]replacement {
	dir := filepath.Join(s.cfg.DataDir, replacementDir)
	entries, err := os.ReadDir(dir)
	if err != nil {
		return nil // none was ever saved
	}
	out := map[metainfo.Hash][]replacement{}
	for _, e := range entries {
		parts := strings.Split(e.Name(), ".")
		if len(parts) != 3 || parts[2] != "torrent" {
			continue
		}
		var h metainfo.Hash
		owner, err := strconv.ParseInt(parts[1], 10, 64)
		if err != nil || h.FromHexString(parts[0]) != nil {
			continue
		}
		st, err := e.Info()
		if err != nil {
			continue // removed just now
		}
		out[h] = append(out[h], replacement{owner: owner, path: filepath.Join(dir, e.Name()), saved: st.ModTime().UnixNano()})
	}
	return out
}

// SaveReplacement records mi as the .torrent owner's seed of old announces with
// from the next SyncTwins on. The original .torrent undoes it (undone).
func (s *Streamer) SaveReplacement(old metainfo.Hash, owner int64, mi *metainfo.MetaInfo) (undone bool, err error) {
	s.replaceMu.Lock()
	defer s.replaceMu.Unlock()
	if mi.HashInfoBytes() == old {
		if err := os.Remove(s.replacementPath(old, owner)); err != nil && !errors.Is(err, os.ErrNotExist) {
			return false, err
		}
		return true, nil
	}
	if err := s.checkReplacement(old, mi); err != nil {
		return false, err
	}
	if s.inClient(mi.HashInfoBytes()) && !s.isTwin(old, mi.HashInfoBytes()) {
		return false, ErrReplacementActive
	}
	return false, s.writeReplacement(old, owner, mi)
}

func (s *Streamer) replacementPath(old metainfo.Hash, owner int64) string {
	return filepath.Join(s.cfg.DataDir, replacementDir, fmt.Sprintf("%s.%d.torrent", old.HexString(), owner))
}

func (s *Streamer) isTwin(old, hash metainfo.Hash) bool {
	tw := s.twinOf(old)
	return tw != nil && tw.t.InfoHash() == hash
}

func (s *Streamer) writeReplacement(old metainfo.Hash, owner int64, mi *metainfo.MetaInfo) error {
	dir := filepath.Join(s.cfg.DataDir, replacementDir)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	f, err := os.CreateTemp(dir, "new-*") // 0600
	if err != nil {
		return err
	}
	defer func() { _ = os.Remove(f.Name()) }() // gone once renamed
	if err := errors.Join(mi.Write(f), f.Sync(), f.Close()); err != nil {
		return err
	}
	return os.Rename(f.Name(), s.replacementPath(old, owner))
}

// checkReplacement: mi must describe the bytes of old, piece by piece and file
// by file, and announce to a seed tracker. Only the names may differ: the files
// are read from where old has them, by their position.
func (s *Streamer) checkReplacement(old metainfo.Hash, mi *metainfo.MetaInfo) error {
	cached := s.loadCachedMetainfo(old)
	if cached == nil || cached.HashInfoBytes() != old {
		return ErrReplacementNoOriginal
	}
	was, err := cached.UnmarshalInfo()
	if err != nil {
		return ErrReplacementNoOriginal
	}
	now, err := mi.UnmarshalInfo()
	if err != nil || !sameContent(&was, &now) {
		return ErrReplacementMismatch
	}
	if len(s.seedTiers(mi.UpvertedAnnounceList())) == 0 {
		return ErrReplacementTracker
	}
	return nil
}

func sameContent(a, b *metainfo.Info) bool {
	if !a.HasV1() || !b.HasV1() || a.HasV2() || b.HasV2() || a.PieceLength != b.PieceLength || !bytes.Equal(a.Pieces, b.Pieces) {
		return false
	}
	return slices.EqualFunc(a.UpvertedFiles(), b.UpvertedFiles(), func(x, y metainfo.FileInfo) bool {
		return x.Length == y.Length && strings.Contains(x.Attr, "p") == strings.Contains(y.Attr, "p")
	})
}
