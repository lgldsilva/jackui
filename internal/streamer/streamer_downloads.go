package streamer

import "strings"

// RegisterDownload protects `name` from eviction — the downloads worker is
// pulling it from the swarm and the user hasn't watched it yet. Must be called
// for every download the user adds to the download queue.
func (s *Streamer) RegisterDownload(name string) {
	if name == "" {
		return
	}
	s.mu.Lock()
	if s.downloads == nil {
		s.downloads = make(map[string]struct{})
	}
	s.downloads[name] = struct{}{}
	s.mu.Unlock()
}

// UnregisterDownload removes the eviction protection. Call after the
// download completes or is cancelled. Idempotent.
func (s *Streamer) UnregisterDownload(name string) {
	s.mu.Lock()
	delete(s.downloads, name)
	s.mu.Unlock()
}

// IsDownloadProtected reports whether `name` is currently in the download
// protection set. Used by tests + the cache eviction code.
//
// anacrolix writes SINGLE-FILE downloads as "<name>.part" until the download
// finishes — while `t.Name()` (which the worker registers) does NOT include
// the suffix. Without this tolerance, enforceCacheLimit passes "<name>.part"
// and looks it up in a set that only has "<name>", then concludes the file is
// NOT protected and the LRU deletes the .part — anacrolix loses the pieces on
// disk and starts over from zero. (Multi-file torrents don't suffer because the
// entry is the directory, whose name matches t.Name() exactly.)
func (s *Streamer) IsDownloadProtected(name string) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.protectedLocked(name)
}

// protectedLocked reports whether name (tolerating the single-file ".part"
// suffix) is a registered download or retained data. Caller holds s.mu.
func (s *Streamer) protectedLocked(name string) bool {
	stripped := strings.TrimSuffix(name, ".part")
	for _, set := range []map[string]struct{}{s.downloads, s.retained} {
		if _, ok := set[name]; ok {
			return true
		}
		if _, ok := set[stripped]; ok && stripped != name {
			return true
		}
	}
	return false
}

// evictionBlocked reports whether a top-level DataDir entry `name` must be kept
// RIGHT NOW because it belongs to a currently-loaded torrent or a protected
// download. Re-checked under the lock immediately before deletion to close the
// TOCTOU window between Stats()'s snapshot (which drops the lock before walking
// the filesystem) and the actual RemoveAll: a stream that started in that gap
// is in s.active by now, and deleting its file would pull the rug out from under
// an in-flight HLS transcode ("torrent closed" → demux I/O error → segment 404).
// Favorites are intentionally not re-checked here — they were already filtered at
// snapshot time and a torrent rarely becomes a favorite within the eviction loop.
func (s *Streamer) evictionBlocked(name string) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	// Match active torrents by their on-disk name (t.Name()), tolerating the
	// single-file ".part" suffix anacrolix uses while a download is in flight.
	stripped := strings.TrimSuffix(name, ".part")
	for _, e := range s.active {
		if tn := e.t.Name(); tn == name || tn == stripped {
			return true
		}
	}
	return s.protectedLocked(name)
}

// RetainFiles keeps name's on-disk data from the cache GC WITHOUT keeping its
// torrent alive: unlike RegisterDownload, a retained name is invisible to every
// keep-alive guard (ReleaseViewer, dropIfStillIdle, the idle reaper, drop),
// which read only the downloads set. The downloads worker retains the data of
// archived rows: it must survive until the row is unarchived, but nothing may
// keep downloading or seeding it meanwhile. Idempotent.
func (s *Streamer) RetainFiles(name string) {
	if name == "" {
		return
	}
	s.mu.Lock()
	if s.retained == nil {
		s.retained = make(map[string]struct{})
	}
	s.retained[name] = struct{}{}
	s.mu.Unlock()
}

// SetRetainedFiles replaces the whole retained set (see RetainFiles). The
// downloads worker owns it and re-derives it from the archived rows on every
// archive sweep, so a deleted or unarchived row's retention never leaks.
func (s *Streamer) SetRetainedFiles(names []string) {
	set := make(map[string]struct{}, len(names))
	for _, n := range names {
		if n != "" {
			set[n] = struct{}{}
		}
	}
	s.mu.Lock()
	s.retained = set
	s.mu.Unlock()
}

// DemoteDownload turns name's keep-alive registration into a retention: its
// data stays protected from the cache GC, but its torrent can be dropped. Used
// when the last row that drives a torrent is archived while an inactive row
// (paused sibling, registered at boot) still holds the name.
func (s *Streamer) DemoteDownload(name string) {
	if name == "" {
		return
	}
	s.mu.Lock()
	delete(s.downloads, name)
	if s.retained == nil {
		s.retained = make(map[string]struct{})
	}
	s.retained[name] = struct{}{}
	s.mu.Unlock()
}

// HoldsDownload reports whether name (tolerating the single-file ".part"
// suffix) is in the keep-alive download set (RegisterDownload) — the set
// every keep-alive guard reads — as opposed to merely retained (RetainFiles).
func (s *Streamer) HoldsDownload(name string) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	if _, ok := s.downloads[name]; ok {
		return true
	}
	_, ok := s.downloads[strings.TrimSuffix(name, ".part")]
	return ok
}
