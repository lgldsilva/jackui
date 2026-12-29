package streamer

import (
	"errors"
	"fmt"
	"log"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"github.com/anacrolix/torrent/metainfo"

	"github.com/lgldsilva/jackui/internal/diskutil"
)

// ─── Cache management ───────────────────────────────────────────────────────

// CacheEntry describes one item on disk in the cache directory.
type CacheEntry struct {
	Path       string    `json:"path"` // relative to DataDir
	Size       int64     `json:"size"`
	ModTime    time.Time `json:"modTime"`
	IsActive   bool      `json:"isActive"`   // currently being downloaded/seeded
	IsFavorite bool      `json:"isFavorite"` // evicted LAST — only when nothing else can bring the cache under the cap
	// InfoHash is the torrent's hex-encoded SHA1 info hash. Populated when the
	// torrent is either active or has a persisted .torrent in metainfoDir.
	// Empty string when we can't resolve the hash — the UI hides Play in that case.
	InfoHash string `json:"infoHash,omitempty"`
}

// CacheStats summarizes disk usage of the streaming cache.
type CacheStats struct {
	DataDir   string       `json:"dataDir"`
	TotalSize int64        `json:"totalSize"`
	MaxSize   int64        `json:"maxSize"`   // 0 = unlimited
	NumActive int          `json:"numActive"` // currently loaded torrents
	Entries   []CacheEntry `json:"entries"`
	// Filesystem footprint of the disk hosting DataDir (0 = statfs unavailable).
	DiskFree  int64 `json:"diskFree"`
	DiskTotal int64 `json:"diskTotal"`
	// Lifetime LRU eviction counters (since process start).
	EvictedCount   int64      `json:"evictedCount"`
	EvictedBytes   int64      `json:"evictedBytes"`
	LastEvictionAt *time.Time `json:"lastEvictionAt,omitempty"`
	// ExpiryBlocked says why the TTL removes nothing ("" = it is not blocked).
	ExpiryBlocked string `json:"expiryBlocked,omitempty"`
	// ExpiryBlockedBy counts the favourites behind ExpiryBlockedFavorites.
	ExpiryBlockedBy int `json:"expiryBlockedBy,omitempty"`
}

// Stats walks the DataDir and returns disk usage stats.
// "Active" entries are torrents currently loaded in memory (likely being read).
func (s *Streamer) Stats() (*CacheStats, error) {
	return s.cacheStats(false)
}

// cacheStats builds the snapshot. reuseSizes lets the once-a-minute cap check
// take idle entries' sizes from the size cache instead of re-walking them;
// Stats() (the cache UI) always measures.
func (s *Streamer) cacheStats(reuseSizes bool) (*CacheStats, error) {
	st := &CacheStats{
		DataDir: s.cfg.DataDir,
		MaxSize: s.cfg.MaxCacheSize,
	}

	activeNames, nameToHash, numActive := s.buildActiveMaps()
	st.NumActive = numActive

	s.augmentNameToHashFromMetainfo(nameToHash)

	entries, err := os.ReadDir(s.cfg.DataDir)
	if err != nil {
		if os.IsNotExist(err) {
			return st, nil
		}
		return nil, err
	}

	isFavorite := s.favoriteLookup()
	present := make(map[string]struct{}, len(entries))
	for _, ent := range entries {
		// Skip internal bookkeeping (dot-prefixed): .metainfo (serialized
		// .torrent cache), .piece-completion-dl (open Bolt piece DB), art/thumbs
		// dirs. Walking them let LRU eviction delete live bookkeeping, and their
		// bytes never belonged in the user-facing cache total anyway. Mirrors
		// ClearAll's dot-prefix skip.
		name := ent.Name()
		if strings.HasPrefix(name, ".") {
			continue
		}
		present[name] = struct{}{}
		// Volatile = may still grow: loaded, or a download in progress. Retained
		// data (archived rows) is inactive, so its cached size stays valid.
		volatile := activeNames[name] || activeNames[strings.TrimSuffix(name, ".part")] || s.HoldsDownload(name)
		size, mtime, err := s.entrySize(name, volatile, reuseSizes)
		if err != nil {
			continue
		}
		st.Entries = append(st.Entries, CacheEntry{
			Path:       name,
			Size:       size,
			ModTime:    mtime,
			IsActive:   activeNames[name],
			IsFavorite: isFavorite(name),
			InfoHash:   nameToHash[name],
		})
		st.TotalSize += size
	}
	s.sizes.retain(present)

	sort.Slice(st.Entries, func(i, j int) bool {
		return st.Entries[i].ModTime.After(st.Entries[j].ModTime)
	})

	st.DiskFree, st.DiskTotal = diskutil.Usage(s.cfg.DataDir)

	s.evictMu.Lock()
	st.EvictedCount = s.evictedCount
	st.EvictedBytes = s.evictedBytes
	if !s.lastEvictionAt.IsZero() {
		last := s.lastEvictionAt
		st.LastEvictionAt = &last
	}
	s.evictMu.Unlock()
	st.ExpiryBlocked, st.ExpiryBlockedBy = s.expiryBlock()

	return st, nil
}

func (s *Streamer) buildActiveMaps() (map[string]bool, map[string]string, int) {
	s.mu.Lock()
	defer s.mu.Unlock()
	activeNames := make(map[string]bool, len(s.active))
	nameToHash := make(map[string]string, len(s.active))
	for h, e := range s.active {
		name := e.t.Name()
		activeNames[name] = true
		nameToHash[name] = h.HexString()
	}
	return activeNames, nameToHash, len(s.active)
}

// ClearAll drops every active torrent and wipes the DataDir, *except* favorites.
// Favorites are preserved on disk; their active torrent is dropped but files remain.
func (s *Streamer) ClearAll() error {
	keeps, err := s.newCacheKeeper() // before anything stops: it may refuse
	if errors.Is(err, os.ErrNotExist) {
		err = nil // no cache folder: the listing below finds nothing
	}
	if err != nil {
		return err
	}
	s.mu.Lock()
	hashes := make([]metainfo.Hash, 0, len(s.active))
	for h := range s.active {
		hashes = append(hashes, h)
	}
	s.mu.Unlock()
	// Through drop(): a torrent someone is watching (viewer lease) or a
	// protected background download survives "clear cache" — it used to be
	// torn down mid-playback — and the verified-file keys are purged with it.
	// Survivors stay in s.active, so evictionBlocked keeps their bytes below.
	for _, h := range hashes {
		_ = s.drop(h, true)
	}

	entries, err := os.ReadDir(s.cfg.DataDir)
	if err != nil {
		if os.IsNotExist(err) {
			return nil
		}
		return err
	}
	for _, ent := range entries {
		// Skip favorites + internal bookkeeping files
		name := ent.Name()
		if strings.HasPrefix(name, ".") {
			continue
		}
		if s.favs != nil && s.isFavoriteBG(name) {
			continue
		}
		// Preserve entries protected by an active torrent or the downloads
		// registry: in legacy storage mode completed downloads live INSIDE
		// DataDir, and "clear cache" used to delete them while the downloads
		// DB row still said completed.
		if s.evictionBlocked(name) {
			continue
		}
		if held, err := keeps(name); err != nil {
			return err
		} else if held {
			continue
		}
		_ = os.RemoveAll(filepath.Join(s.cfg.DataDir, name))
	}
	return nil
}

// ClearEntry removes a specific cache entry from disk (by relative path).
// Refuses if the entry is favorited (use Favorites().Remove first).
// If the torrent is currently active, it is dropped first.
func (s *Streamer) ClearEntry(name string) error {
	clean, err := cleanCacheEntryName(name)
	if err != nil {
		return err
	}
	if s.favs != nil && s.isFavoriteBG(clean) {
		return fmt.Errorf("entry %q is a favorite — unfavorite it before removing", clean)
	}
	if _, err := os.Lstat(filepath.Join(s.cfg.DataDir, clean)); err == nil {
		if err := s.entryFree(clean); err != nil {
			return err
		}
	}
	if err := s.dropEntryTorrent(clean); err != nil {
		return err
	}
	if s.evictionBlocked(clean) {
		return fmt.Errorf("entry %q is protected by an active download", clean)
	}
	name = clean
	full := filepath.Join(s.cfg.DataDir, filepath.Clean(name))
	// Safety: refuse to delete outside DataDir. Strict prefix only — an entry
	// EQUAL to DataDir itself is never a valid target.
	abs, err := filepath.Abs(full)
	if err != nil {
		return err
	}
	dirAbs, err := filepath.Abs(s.cfg.DataDir)
	if err != nil {
		return err
	}
	if !strings.HasPrefix(abs, dirAbs+string(os.PathSeparator)) {
		return fmt.Errorf("invalid path")
	}
	return os.RemoveAll(full)
}

// entryFree is nil when nobody keeps anything in the entry.
func (s *Streamer) entryFree(name string) error {
	keeps, err := s.newCacheKeeper()
	if err != nil {
		return err
	}
	held, err := keeps(name)
	if err == nil && held {
		err = fmt.Errorf("entry %q holds finished downloads or a configured folder", name)
	}
	return err
}

// enforceCacheLimit evicts oldest inactive entries until total size <= maxSize.
// Only inactive entries are touched — active torrents are protected.
// Two-tier LRU: plain entries go first; favorites are only touched when the
// cache is STILL over the cap after every non-favorite candidate is gone.
// Favorites are "evicted last", not "never": with a never-evict rule a cache
// full of favorites stays over MaxCacheSize forever, silently breaking the cap.
func (s *Streamer) enforceCacheLimit() {
	if s.cfg.MaxCacheSize <= 0 {
		return
	}
	stats, err := s.cacheStats(true)
	if err != nil {
		return
	}
	if stats.TotalSize <= s.cfg.MaxCacheSize {
		return
	}

	keeps, err := s.newCacheKeeper()
	if err != nil {
		log.Printf("streamer: cache over its limit but not cleaned: %v", err)
		return
	}

	// Oldest-first (LRU by mtime) within each tier. mtime is stamped with the
	// entry's lastAccess at idle-drop time (dropIdleTorrents), so ordering means
	// "least recently USED" (played or written), not "downloaded longest ago".
	// Active torrents and in-flight background downloads are protected from
	// eviction entirely; favorites are deferred to tier 2.
	plain := make([]CacheEntry, 0, len(stats.Entries))
	favorited := make([]CacheEntry, 0)
	for _, e := range stats.Entries {
		if e.IsActive || s.IsDownloadProtected(e.Path) {
			continue
		}
		if e.IsFavorite {
			favorited = append(favorited, e)
			continue
		}
		plain = append(plain, e)
	}
	sort.Slice(plain, func(i, j int) bool {
		return plain[i].ModTime.Before(plain[j].ModTime)
	})

	remaining := s.evictCandidates(plain, stats.TotalSize, keeps)
	if remaining <= s.cfg.MaxCacheSize {
		return
	}

	// Tier 2: still over the cap (cache full of favorites) — evict favorites
	// oldest-first. The favorite FLAG stays in the DB; only the cached bytes go
	// (next playback re-downloads). Without this tier the cap is unenforceable.
	sort.Slice(favorited, func(i, j int) bool {
		return favorited[i].ModTime.Before(favorited[j].ModTime)
	})
	s.evictCandidates(favorited, remaining, keeps)
}

// evictCandidates deletes entries oldest-first until total size drops to/below
// MaxCacheSize. `candidates` are the entries that looked evictable at snapshot
// time; each is re-checked with evictionBlocked under the lock right before
// removal, so one that became active in the gap is skipped instead of deleted.
// Returns the total size left after eviction so callers can chain a second tier.
func (s *Streamer) evictCandidates(candidates []CacheEntry, total int64, keeps cacheKeeper) int64 {
	current := total
	for _, e := range candidates {
		if current <= s.cfg.MaxCacheSize {
			break
		}
		// Re-check under the lock: a play may have started between the Stats()
		// snapshot and now, loading this entry into s.active. Deleting it then
		// would kill the file out from under an active HLS transcode.
		if s.evictionBlocked(e.Path) {
			continue
		}
		held, err := keeps(e.Path)
		if err != nil {
			log.Printf("streamer: cache over its limit but not cleaned: %v", err)
			break
		}
		if held {
			continue
		}
		log.Printf("streamer: cache over %s, evicting %s (%s, mtime=%s)",
			fmtBytes(s.cfg.MaxCacheSize), e.Path, fmtBytes(e.Size), e.ModTime.Format(time.RFC3339))
		if err := os.RemoveAll(filepath.Join(s.cfg.DataDir, e.Path)); err == nil {
			current -= e.Size
			s.recordEviction(e.Size)
		}
	}
	return current
}

// recordEviction bumps the lifetime eviction counters surfaced by Stats().
func (s *Streamer) recordEviction(bytes int64) {
	s.evictMu.Lock()
	s.evictedCount++
	s.evictedBytes += bytes
	s.lastEvictionAt = time.Now()
	s.evictMu.Unlock()
}

func fmtBytes(n int64) string {
	const k = 1024
	if n < k {
		return fmt.Sprintf("%d B", n)
	}
	units := []string{"KB", "MB", "GB", "TB"}
	v := float64(n) / k
	u := 0
	for v >= k && u < len(units)-1 {
		v /= k
		u++
	}
	return fmt.Sprintf("%.2f %s", v, units[u])
}

// cleanCacheEntryName normalizes a user-supplied cache entry name and rejects
// anything that is not a regular top-level entry: "."/".." used to wipe the
// whole DataDir, and "sub/../.metainfo" cleaned to the internal .metainfo dir
// (dot-entries are bookkeeping — ClearAll skips them too).
func cleanCacheEntryName(name string) (string, error) {
	clean := filepath.Clean(name)
	first := strings.SplitN(clean, string(os.PathSeparator), 2)[0]
	if clean == "." || filepath.IsAbs(clean) || strings.HasPrefix(first, ".") {
		return "", fmt.Errorf("invalid cache entry %q", name)
	}
	return clean, nil
}

// dropEntryTorrent stops the active torrent stored under entry name, honouring
// viewer leases and download protection: deleting the bytes under a torrent
// someone is still watching would break that playback.
func (s *Streamer) dropEntryTorrent(name string) error {
	s.mu.Lock()
	var hash metainfo.Hash
	found := false
	for h, e := range s.active {
		if e.t.Name() == name {
			hash, found = h, true
			break
		}
	}
	s.mu.Unlock()
	if !found {
		return nil
	}
	if err := s.drop(hash, true); err != nil && !errors.Is(err, ErrTorrentNotActive) {
		return fmt.Errorf("entry %q is in use: %w", name, err)
	}
	return nil
}
