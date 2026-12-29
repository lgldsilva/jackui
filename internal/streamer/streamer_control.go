package streamer

import (
	"fmt"
	"sort"
	"strings"

	"github.com/anacrolix/torrent"
	"github.com/anacrolix/torrent/metainfo"
	"github.com/anacrolix/torrent/types"
)

// Control: pause/resume/priority/active-list — extracted from streamer.go.
// Pause soft-pauses a torrent by zeroing its max established connections.
// anacrolix lacks a native Pause; this is the closest equivalent — existing
// peers drop off as TCP keepalives expire, and no new peers are accepted.
// On-disk pieces stay, so Resume picks up where we left off.
func (s *Streamer) Pause(hash metainfo.Hash) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	e, ok := s.active[hash]
	if !ok {
		return ErrTorrentNotActive
	}
	if e.paused {
		return nil // idempotent
	}
	e.t.SetMaxEstablishedConns(0)
	e.paused = true
	return nil
}

// Resume re-enables peer connections previously zeroed by Pause. Idempotent.
func (s *Streamer) Resume(hash metainfo.Hash) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	e, ok := s.active[hash]
	if !ok {
		return ErrTorrentNotActive
	}
	if !e.paused {
		return nil
	}
	e.t.SetMaxEstablishedConns(s.connsForLocked(e))
	e.paused = false
	return nil
}

// SetPriority changes the requested piece priority of every WANTED file in the
// torrent; files nobody selected stay unselected, so the label never starts a
// download. anacrolix uses this to bias the request scheduler — "high" pieces
// will be fetched before "normal", which precede "low". Accepted labels:
// "low" | "normal" | "high" ("none" would deselect every file for good: only
// SetFilePriority takes it).
func (s *Streamer) SetPriority(hash metainfo.Hash, label string) error {
	prio, ok := priorityFromLabel(label)
	if !ok || prio == types.PiecePriorityNone {
		return fmt.Errorf("invalid priority %q (want low|normal|high)", label)
	}
	s.prioMu.Lock()
	defer s.prioMu.Unlock()
	s.mu.Lock()
	e, found := s.active[hash]
	if !found {
		s.mu.Unlock()
		return ErrTorrentNotActive
	}
	t, whole := e.t, e.wholeWanted == e.t
	e.priority = strings.ToLower(label)
	s.mu.Unlock()
	// Two client-lock round trips per file: a 14k-file pack must not hold s.mu
	// for that long.
	for _, f := range t.Files() {
		if whole || f.Priority() != types.PiecePriorityNone {
			f.SetPriority(prio)
		}
	}
	return nil
}

// SetWholeWanted records whether the torrent is wanted as a whole. DownloadAll
// raises PIECE priorities only, so every file still reads as unselected and
// SetPriority could not tell such a torrent from a stream-only one. Callers
// pair true with a DownloadAll right after it (it offers what the cache has
// again, see seedGate) and false with CancelPieces.
func (s *Streamer) SetWholeWanted(hash metainfo.Hash, wanted bool) {
	s.prioMu.Lock()
	defer s.prioMu.Unlock()
	s.mu.Lock()
	e, ok := s.active[hash]
	if !ok {
		s.mu.Unlock()
		return
	}
	t := e.t
	e.wholeWanted = nil
	if wanted {
		e.wholeWanted = t
	}
	s.mu.Unlock()
	if wanted && t != nil && t.Info() != nil {
		s.offerPieces(t, pieceSpan{0, t.NumPieces()})()
	}
}

// CancelWholeDownload releases only the handle marked by SetWholeWanted.
// The worker restores the remaining per-file selections on that handle.
func (s *Streamer) CancelWholeDownload(hash metainfo.Hash) *torrent.Torrent {
	s.prioMu.Lock()
	defer s.prioMu.Unlock()
	s.mu.Lock()
	e := s.active[hash]
	if e == nil || e.t == nil || e.wholeWanted != e.t {
		s.mu.Unlock()
		return nil
	}
	t := e.t
	e.wholeWanted = nil
	s.mu.Unlock()
	t.CancelPieces(0, t.NumPieces())
	return t
}

// ActiveList returns a snapshot of every torrent currently loaded by the
// streamer, formatted for the Transmission-style downloads UI. Each entry has
// rate samples taken under the streamer lock so the numbers are consistent
// across the slice.
func (s *Streamer) ActiveList() []*TorrentInfo {
	s.mu.Lock()
	entries := make([]*entry, 0, len(s.active))
	for _, e := range s.active {
		entries = append(entries, e)
	}
	s.mu.Unlock()

	out := make([]*TorrentInfo, 0, len(entries))
	for _, e := range entries {
		info := s.buildInfo(e, false)
		s.mu.Lock()
		info.Status = statusForLocked(e)
		info.Priority = e.priority
		s.mu.Unlock()
		out = append(out, info)
	}
	// Deterministic order — by name — avoids the UI rows shuffling on each poll.
	sort.Slice(out, func(i, j int) bool { return out[i].Name < out[j].Name })
	return out
}

// PauseAll soft-pauses every active torrent. Returns the count of newly paused
// torrents (already-paused ones are not double-counted).
func (s *Streamer) PauseAll() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	n := 0
	for _, e := range s.active {
		if e.paused {
			continue
		}
		e.t.SetMaxEstablishedConns(0)
		e.paused = true
		n++
	}
	return n
}

// ResumeAll re-enables every soft-paused torrent.
func (s *Streamer) ResumeAll() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	n := 0
	for _, e := range s.active {
		if !e.paused {
			continue
		}
		e.t.SetMaxEstablishedConns(s.connsForLocked(e))
		e.paused = false
		n++
	}
	return n
}

func (s *Streamer) ListenPort() int {
	return s.cfg.ListenPort
}

// statusForLocked returns the Transmission-style status label. Caller holds s.mu.
func statusForLocked(e *entry) string {
	if e.paused {
		return "paused"
	}
	t := e.t
	if t.Info() == nil {
		return "fetching-metadata"
	}
	if t.BytesCompleted() >= t.Length() && t.Length() > 0 {
		if t.Seeding() {
			return "seeding"
		}
		return "complete"
	}
	return "downloading"
}

// priorityFromLabel parses the user-facing string into an anacrolix priority.
func priorityFromLabel(label string) (types.PiecePriority, bool) {
	switch strings.ToLower(strings.TrimSpace(label)) {
	case "none":
		return types.PiecePriorityNone, true
	case "low":
		return types.PiecePriorityNormal, true
	case "", "normal":
		return types.PiecePriorityHigh, true
	case "high":
		return types.PiecePriorityNow, true
	}
	return 0, false
}

func labelFromPriority(prio types.PiecePriority) string {
	switch prio {
	case types.PiecePriorityNone:
		return "none"
	case types.PiecePriorityNormal:
		return "low"
	case types.PiecePriorityHigh:
		return "normal"
	case types.PiecePriorityNow:
		return "high"
	default:
		return "normal"
	}
}

// SetFilePriority changes the priority of a single file in the active torrent.
func (s *Streamer) SetFilePriority(hash metainfo.Hash, fileIdx int, label string) error {
	prio, ok := priorityFromLabel(label)
	if !ok {
		return fmt.Errorf("invalid priority %q (want none|low|normal|high)", label)
	}
	s.mu.Lock()
	e, found := s.active[hash]
	if !found {
		s.mu.Unlock()
		return ErrTorrentNotActive
	}
	t := e.t
	s.mu.Unlock()
	files := t.Files()
	if fileIdx < 0 || fileIdx >= len(files) {
		return fmt.Errorf(errFileIndexOutOfRange, fileIdx)
	}
	if prio != types.PiecePriorityNone {
		s.ShowFile(files[fileIdx])
	}
	files[fileIdx].SetPriority(prio)
	return nil
}
