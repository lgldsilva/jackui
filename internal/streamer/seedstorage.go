package streamer

import (
	"log"
	"os"
	"path/filepath"
	"strings"

	g "github.com/anacrolix/generics"
	"github.com/anacrolix/torrent/metainfo"
	"github.com/anacrolix/torrent/storage"

	"github.com/lgldsilva/jackui/internal/atrest"
	"github.com/lgldsilva/jackui/internal/atreststorage"
	"github.com/lgldsilva/jackui/internal/boundedfs"
)

// relocatedStorage builds a per-torrent file storage whose paths resolve to each
// internal file's REAL on-disk location via the FilePathResolver. It lets
// anacrolix verify and SEED a download wherever its files actually live — e.g. a
// completed download moved out of the small SSD cache to bulk storage — instead
// of looking only under DataDir and re-downloading everything. Works for
// multi-file torrents (each file resolved by index) and survives renames (the
// resolver returns the actual path). Each torrent gets its own storage, so
// different torrents can live in different places.
//
// Returns nil — caller falls back to the default DataDir storage — when there's
// no resolver, the layout can't be resolved, or file 0 still lives under DataDir
// (where the default storage already points). Only relocations OUTSIDE DataDir
// switch to this storage, so the normal streaming/download paths are unchanged.
// Pieces that touch a relocated file are read-only (readOnlyClient): they are
// verified and seeded from disk but never written. Files that fall back to
// DataDir stay writable.
// EncryptedSeedLayout maps a torrent's resolved plaintext paths to the
// protected containers that hold them, for seeding an encrypted mount. ok is
// false when the files do not belong to an encrypted mount (or any path could
// not be resolved, in which case the caller must not fall back to plaintext
// storage: the torrent would be re-downloaded over the user's data).
type EncryptedSeedLayout interface {
	// encrypted is true when the files live in an encrypted mount. containers
	// may then be incomplete (an unresolved or pre-migration file): the caller
	// builds the adapter anyway so OpenTorrent fails loudly instead of falling
	// back to plaintext storage.
	EncryptedSeedLayout(plain map[int]string) (root string, scopeKey []byte, containers map[int]string, encrypted bool)
}

// SetEncryptedSeedLayout installs the provider wired at boot. nil disables
// encrypted seeding relocation.
func (s *Streamer) SetEncryptedSeedLayout(p EncryptedSeedLayout) {
	s.mu.Lock()
	s.encSeedLayout = p
	s.mu.Unlock()
}

func (s *Streamer) relocatedStorage(info *metainfo.Info, hash metainfo.Hash) storage.ClientImpl {
	raw := s.relocatedLayoutRaw(info, hash)
	// Encrypted mounts first: the plaintext paths in the DB no longer exist on
	// disk (only containers do), so outsideDataDir would reject them.
	if client := s.encryptedRelocatedStorage(raw); client != nil {
		return client
	}
	layout := s.regularFilesOnly(raw)
	if len(layout) == 0 || !s.outsideDataDir(layout[0]) {
		return nil
	}
	relocated := newFileIndexSet()
	return readOnlyClient{relocated: relocated, inner: storage.NewFileOpts(storage.NewFileClientOpts{
		// ClientBaseDir only roots the FilePathMaker fallback below.
		ClientBaseDir: s.cfg.DataDir,
		// Completion must come from a real hash check ("verify passes"), never
		// from file names: part files are OFF, because with them anacrolix (a)
		// marks a final-named file complete by size alone and (b) renames a file
		// that fails verification to <name>.part — making a user's bulk file
		// vanish. Completion persists in the shared download DB (distinct from the
		// default client's Bolt, so no lock clash), so only the first activation
		// hashes the bulk file; later boots/reseeds reuse the verdict.
		PieceCompletion: s.relocatedPieceCompletion(),
		UsePartFiles:    g.Some(false),
		// Root the torrent at "/" so each file's absolute real path is used
		// verbatim (joined under "/", it stays a valid sub-path).
		TorrentDirMaker: func(string, *metainfo.Info, metainfo.Hash) string { return string(os.PathSeparator) },
		FilePathMaker:   s.layoutFilePathMaker(info, layout, relocated.add),
	})}
}

// statFS stats relocated files: bounded only under the Drive seed roots
// (a hung mount reads as missing), plain for local disks.
func (s *Streamer) statFS() interface {
	Stat(string) (os.FileInfo, error)
} {
	if s.mountFS != nil {
		return s.mountFS
	}
	return boundedfs.DriveMounts
}

// relocatedPieceCompletion is the shared persistent DB when available, else an
// in-memory map (re-verified on each activation).
// encryptedRelocatedStorage builds the read-only seeding storage for a torrent
// whose completed files live in an encrypted mount. It maps every plaintext
// path to its container and lets atreststorage verify/read pieces from them.
func (s *Streamer) encryptedRelocatedStorage(layout map[int]string) storage.ClientImpl {
	s.mu.Lock()
	p := s.encSeedLayout
	s.mu.Unlock()
	if p == nil {
		return nil
	}
	root, key, containers, encrypted := p.EncryptedSeedLayout(layout)
	if !encrypted || root == "" || len(key) != atrest.KeySize {
		return nil
	}
	client, err := atreststorage.NewClient(atreststorage.Spec{
		BaseDir:    root,
		ScopeKey:   key,
		SeedPaths:  containers,
		Completion: s.relocatedPieceCompletion(),
	})
	if err != nil {
		log.Printf("streamer: encrypted seed storage: %v", err)
		return nil
	}
	relocated := newFileIndexSet()
	for i := range containers {
		relocated.add(i)
	}
	return readOnlyClient{relocated: relocated, inner: client}
}

func (s *Streamer) relocatedPieceCompletion() storage.PieceCompletion {
	if s.dlPieceCompletion != nil {
		return s.dlPieceCompletion
	}
	return storage.NewMapPieceCompletion()
}

// outsideDataDir is true only when p0 (file 0's resolved path) is a real file
// outside DataDir (statFS: on a hung Drive mount it reads as missing).
func (s *Streamer) outsideDataDir(p0 string) bool {
	if p0 == "" {
		return false
	}
	if st, err := s.statFS().Stat(p0); err != nil || st.IsDir() {
		return false
	}
	absData, _ := filepath.Abs(s.cfg.DataDir)
	abs0, _ := filepath.Abs(p0)
	// Still under the cache — default storage already handles it.
	return abs0 != absData && !strings.HasPrefix(abs0, absData+string(os.PathSeparator))
}

func defaultDataDirFilePath(dataDir string, o storage.FilePathMakerOpts) string {
	parts := make([]string, 0, len(o.File.BestPath())+2)
	parts = append(parts, strings.TrimPrefix(dataDir, string(os.PathSeparator)))
	if o.Info.BestName() != metainfo.NoName {
		parts = append(parts, o.Info.BestName())
	}
	parts = append(parts, o.File.BestPath()...)
	return filepath.Join(parts...)
}

// MatchesSeedTrackerCached reports whether the torrent's CACHED metainfo announce
// matches a configured seed-tracker, without activating the torrent. Used at boot
// to decide which completed downloads to auto-reactivate for seeding. Returns
// false when no metainfo is cached or no seed-trackers are configured.
func (s *Streamer) MatchesSeedTrackerCached(hash metainfo.Hash) bool {
	cached := s.loadCachedMetainfo(hash)
	if cached == nil {
		return false
	}
	var anns []string
	for _, tier := range cached.UpvertedAnnounceList() {
		anns = append(anns, tier...)
	}
	s.mu.Lock()
	trackers := s.seedTrackers
	s.mu.Unlock()
	return matchesSeedTracker(anns, trackers)
}
