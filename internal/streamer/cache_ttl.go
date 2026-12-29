package streamer

import (
	"context"
	"log"
	"os"
	"path/filepath"
	"slices"
	"sync"
	"time"

	"github.com/anacrolix/torrent/metainfo"
)

const (
	// MaxCacheTTLDays bounds the setting; larger values are clamped.
	MaxCacheTTLDays = 3650
	// expiryInterval separates two passes. The first runs that long after boot,
	// when seeds and downloads are open again.
	expiryInterval = time.Hour
	// expiryGateWait is how long a pass waits for torrents being opened.
	expiryGateWait = 2 * time.Second
	// expiryReadTimeout bounds each reading of the holds: the second one keeps
	// torrents from opening.
	expiryReadTimeout = 5 * time.Second
	// partSuffix marks the file of an unfinished single-file torrent.
	partSuffix = ".part"
	// expiredDir (in DataDir) holds expired entries until they are deleted.
	expiredDir = ".expired"
)

// Reasons for CacheStats.ExpiryBlocked.
const (
	// ExpiryBlockedDownloads: finished downloads stay in the cache folder, where
	// nothing tells one the user kept from a leftover stream.
	ExpiryBlockedDownloads = "downloads_in_cache"
	// ExpiryBlockedFavorites: some favourite cannot be matched to a torrent, so
	// any entry could be it.
	ExpiryBlockedFavorites = "favorites"
)

type cacheTTL struct {
	after            time.Duration // 0 = off
	favorites        bool          // expire favourites too
	holds            *CacheHolds   // nil = nothing expires
	downloadsInCache bool
	changes          int // bumped by every change of the four above
	next             time.Time
	unidentified     int // favourites that blocked the last pass
	// dropped is when a torrent that left the active set was last used, for a
	// pass running before that reaches the entry's mtime.
	dropped  map[string]time.Time
	reserved func() []string // configured folders, wherever they are
	// emptying serializes the use of expiredDir.
	emptying sync.Mutex
}

// SetCacheTTL makes cached torrents expire after days without use; 0 turns it
// off. Favourites are kept unless favorites is true. Live.
func (s *Streamer) SetCacheTTL(days int, favorites bool) {
	if s == nil {
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	after := time.Duration(min(max(days, 0), MaxCacheTTLDays)) * 24 * time.Hour
	if after == s.ttl.after && favorites == s.ttl.favorites {
		return // an unrelated setting was saved
	}
	s.ttl.after, s.ttl.favorites = after, favorites
	s.ttl.unidentified = 0
	s.ttl.changes++
}

// SetCacheHolds wires what the TTL must respect. downloadsInCache suspends it:
// without a download folder, finished downloads live among the cache entries.
func (s *Streamer) SetCacheHolds(h *CacheHolds, downloadsInCache bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.ttl.holds, s.ttl.downloadsInCache = h, downloadsInCache
	s.ttl.changes++
}

// SetCacheReserved wires the folders this node is configured to use: an entry
// that is, or contains, one of them never expires.
func (s *Streamer) SetCacheReserved(folders func() []string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.ttl.reserved = folders
	s.ttl.changes++
}

func (s *Streamer) expiryBlock() (reason string, favorites int) {
	s.mu.Lock()
	defer s.mu.Unlock()
	switch {
	case s.ttl.after == 0:
		return "", 0
	case s.ttl.downloadsInCache:
		return ExpiryBlockedDownloads, 0
	case s.ttl.unidentified > 0:
		return ExpiryBlockedFavorites, s.ttl.unidentified
	}
	return "", 0
}

// lastUseLocked records when e, about to leave the active set, was last used.
// The caller applies the returned stamp to the disk. Caller holds s.mu.
func (s *Streamer) lastUseLocked(e *entry, at time.Time) accessStamp {
	name := e.t.Name()
	if s.ttl.dropped == nil {
		s.ttl.dropped = map[string]time.Time{}
	}
	s.ttl.dropped[name] = at
	return accessStamp{name: name, at: at}
}

// stampReads writes the last read of the torrents being played to their
// entries, at most hourly, so a crash does not lose it. Only real reads count:
// opening a card probes the swarm and must not renew the TTL.
func (s *Streamer) stampReads() {
	var stamps []accessStamp
	s.mu.Lock()
	for _, e := range s.active {
		if read := e.limits.lastStreamed; read.Sub(e.stampedAt) >= expiryInterval {
			e.stampedAt = read
			stamps = append(stamps, accessStamp{name: e.t.Name(), at: read})
		}
	}
	s.mu.Unlock()
	s.applyAccessStamps(stamps)
}

// expiryTick runs a pass when one is due. Deleting is left to a goroutine: it
// can take minutes, and it also runs with the TTL off, for what a crash left.
func (s *Streamer) expiryTick(now time.Time) {
	s.mu.Lock()
	first, due := s.ttl.next.IsZero(), !now.Before(s.ttl.next)
	if due {
		s.ttl.next = now.Add(expiryInterval)
		// By now these are in the entries' mtimes.
		for name, at := range s.ttl.dropped {
			if now.Sub(at) > 2*expiryInterval {
				delete(s.ttl.dropped, name)
			}
		}
	}
	s.mu.Unlock()
	if !due {
		return
	}
	if !first {
		s.expireStaleCache(now)
	}
	go s.emptyExpired()
}

// staleEntry is a cache entry unused since the cutoff and the torrents it may be of.
type staleEntry struct {
	CacheEntry
	hashes []string
}

// expireStaleCache moves the entries unused for the TTL to expiredDir. Whatever
// cannot be proven free stays: the size cap still bounds the cache.
func (s *Streamer) expireStaleCache(now time.Time) {
	s.mu.Lock()
	after, favorites, holds, changes := s.ttl.after, s.ttl.favorites, s.ttl.holds, s.ttl.changes
	off := after == 0 || holds == nil || s.ttl.downloadsInCache
	s.mu.Unlock()
	if off {
		return
	}
	stats, err := s.cacheStats(true)
	if err != nil {
		log.Printf("streamer: cache expiry skipped: %v", err)
		return
	}
	cutoff := now.Add(-after)
	free := func(from []staleEntry) []staleEntry {
		return s.withoutHeld(from, stats.Entries, holds, cutoff, !favorites)
	}
	victims := free(s.staleEntries(stats.Entries, cutoff))
	if len(victims) == 0 {
		return
	}
	// Everything is asked again with no torrent able to open: one may have been
	// played and stopped, queued or favourited since the walk.
	release, ok := s.HoldAdds(expiryGateWait)
	if !ok {
		return
	}
	defer release()
	victims = free(victims)
	s.mu.Lock()
	changed := s.ttl.changes != changes
	s.mu.Unlock()
	if !changed { // else the next pass applies the new setting
		s.moveExpired(victims, cutoff)
	}
}

// staleEntries lists the idle entries last used before cutoff. One that maps to
// no known torrent is never stale: it may be another subsystem's folder.
func (s *Streamer) staleEntries(entries []CacheEntry, cutoff time.Time) []staleEntry {
	var out []staleEntry
	for _, e := range entries {
		if !e.ModTime.Before(cutoff) || s.evictionBlocked(e.Path) {
			continue
		}
		if hashes := s.miNames.hashesNamed(e.Path); len(hashes) > 0 {
			out = append(out, staleEntry{e, hashes})
		}
	}
	return out
}

// withoutHeld drops the candidates the database holds, all of them when it
// cannot be read or a favourite cannot be told apart.
func (s *Streamer) withoutHeld(from []staleEntry, all []CacheEntry, holds *CacheHolds, cutoff time.Time, keepFavorites bool) []staleEntry {
	if len(from) == 0 {
		s.setUnidentified(0)
		return nil
	}
	ctx, cancel := context.WithTimeout(context.Background(), expiryReadTimeout)
	defer cancel()
	s.mu.Lock()
	folders := s.ttl.reserved
	s.mu.Unlock()
	held, err := holds.load(ctx, cutoff, keepFavorites)
	if err != nil {
		log.Printf("streamer: cache expiry skipped: %v", err)
		return nil
	}
	unidentified := held.unidentified(all)
	s.setUnidentified(unidentified)
	if unidentified > 0 {
		log.Printf("streamer: cache expiry suspended: %d favorite(s) match no known torrent", unidentified)
		return nil
	}
	var out []staleEntry
	for _, e := range from {
		if !held.holds(e.Path, e.hashes) {
			out = append(out, e)
		}
	}
	return s.withoutReserved(out, held, folders)
}

func (s *Streamer) withoutReserved(from []staleEntry, held *heldTorrents, folders func() []string) []staleEntry {
	if len(from) == 0 {
		return nil
	}
	paths := held.paths
	if folders != nil {
		paths = append(paths, folders()...)
	}
	names := make([]string, len(from))
	for i, e := range from {
		names[i] = e.Path
	}
	reserved, err := reservedEntries(s.cfg.DataDir, paths, held.onDrive, names)
	if err != nil {
		log.Printf("streamer: cache expiry skipped: %v", err)
		return nil
	}
	return slices.DeleteFunc(from, func(e staleEntry) bool { return reserved[e.Path] })
}

func (s *Streamer) setUnidentified(n int) {
	s.mu.Lock()
	s.ttl.unidentified = n
	s.mu.Unlock()
}

// moveExpired renames the entries still unused into expiredDir. Caller holds
// addGate (HoldAdds).
func (s *Streamer) moveExpired(victims []staleEntry, cutoff time.Time) {
	if !s.ttl.emptying.TryLock() {
		return // still deleting: the next pass takes them
	}
	defer s.ttl.emptying.Unlock()
	dir := ""
	for _, e := range victims {
		full := filepath.Join(s.cfg.DataDir, e.Path)
		if s.usedSince(e, full, cutoff) {
			continue
		}
		var err error
		if dir == "" {
			dir, err = newTrash(s.cfg.DataDir)
		}
		if err == nil {
			err = os.Rename(full, filepath.Join(dir, e.Path))
		}
		if err != nil {
			log.Printf("streamer: expire %q: %v", e.Path, err)
			continue
		}
		log.Printf("streamer: expired %q (%s, last used %s)", e.Path, fmtBytes(e.Size), e.ModTime.Format(time.RFC3339))
		s.recordEviction(e.Size)
	}
}

// usedSince reports whether the entry is in use or was used after cutoff.
func (s *Streamer) usedSince(e staleEntry, full string, cutoff time.Time) bool {
	if fi, err := os.Lstat(full); err != nil || !fi.ModTime().Before(cutoff) {
		return true
	}
	if s.evictionBlocked(e.Path) || s.ActiveUses(full) {
		return true
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, hex := range e.hashes {
		var h metainfo.Hash
		if h.FromHexString(hex) != nil || s.addWaiters[h] > 0 {
			return true
		}
	}
	for name, at := range s.ttl.dropped {
		if (name == e.Path || name+partSuffix == e.Path) && !at.Before(cutoff) {
			return true
		}
	}
	return false
}
