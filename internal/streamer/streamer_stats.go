package streamer

import (
	"errors"
	"time"

	"github.com/anacrolix/torrent/metainfo"
)

// Stats/peers/rate per torrent — extracted from streamer.go.
// Get returns the current TorrentInfo for an active torrent. Counts as "use":
// refreshes lastAccess, so the activeReadGuard and the idle reaper treat the
// torrent as freshly watched.
func (s *Streamer) Get(hash metainfo.Hash) (*TorrentInfo, error) {
	s.mu.Lock()
	e, ok := s.active[hash]
	if ok {
		e.lastAccess = time.Now()
	}
	s.mu.Unlock()
	if !ok {
		return nil, errTorrentGone
	}
	return s.buildInfo(e, true), nil
}

// GetUntouched returns the same snapshot as Get WITHOUT refreshing lastAccess.
// For MONITORING readers — the Transmission-compat torrent-get polled by the
// *arr stack every ~60s — whose reads must not count as "use": treating them
// as use kept the activeReadGuard permanently armed (explicit user stops were
// silently refused) and pinned torrents against the idle reaper forever.
func (s *Streamer) GetUntouched(hash metainfo.Hash) (*TorrentInfo, error) {
	s.mu.Lock()
	e, ok := s.active[hash]
	s.mu.Unlock()
	if !ok {
		return nil, errTorrentGone
	}
	return s.buildInfo(e, true), nil
}

// errTorrentGone — Get/GetUntouched on a hash no longer in the active set.
var errTorrentGone = errors.New("torrent not found (expired or never added)")

// LiveStats returns a torrent's current down/up rate + connected seeders WITHOUT
// building the full file list. buildInfo (used by Get) iterates t.Files() — a
// 778-file pack walks every file under the client lock, so enriching the
// downloads list via Get made GET /api/downloads take many SECONDS (worse under
// active-download lock contention). The list only needs the per-torrent
// rate/seeders, so this skips the O(files) loop → O(1) per torrent. uploaded is
// the cumulative bytes served THIS session (anacrolix BytesWrittenData; resets on
// re-add). ok=false when the torrent isn't active.
//
// Intentionally does NOT refresh lastAccess: the downloads UI polls this every
// few seconds, and treating that as "use" prevented dropIdleTorrents from ever
// reclaiming finished torrents (mmap of bulk 4K files pinned 1+ GiB RSS each).
// Real use (stream readers, Get, EnsureActive, viewers) still bumps lastAccess.
func (s *Streamer) LiveStats(hash metainfo.Hash) (down, up, uploaded int64, seeders int, ok bool) {
	now := time.Now()
	s.mu.Lock()
	e, exists := s.active[hash]
	if !exists {
		s.mu.Unlock()
		return 0, 0, 0, 0, false
	}
	down, up = sampleRateLocked(e, now)
	t := e.t
	s.mu.Unlock()
	st := t.Stats()
	return down, up, st.BytesWrittenData.Int64(), st.ConnectedSeeders, true
}

// Peers returns a snapshot of the currently-connected peers of an active
// torrent for the downloads inspector. Errors when the torrent isn't active
// (dropped or never opened). The peer set is read live from anacrolix via
// PeerSnapshots; this is the masked-only legacy view (no raw ip/port/connId,
// no encryption claim — direction is not derived here).
func (s *Streamer) Peers(hash metainfo.Hash) ([]PeerInfo, error) {
	snaps, err := s.PeerSnapshots(hash)
	if err != nil {
		return nil, err
	}
	out := make([]PeerInfo, 0, len(snaps))
	for _, snap := range snaps {
		pi := PeerInfo{
			Addr:         snap.Addr,
			Client:       snap.Client,
			Network:      snap.Network,
			Availability: snap.Availability,
			DownRate:     snap.DownRate,
			UpRate:       snap.UpRate,
			Downloaded:   snap.Downloaded,
			Uploaded:     snap.Uploaded,
			IsSeeder:     snap.IsSeeder,
		}
		// Legacy rate-inferred booleans (documented as inferred). The inspector
		// UI ignores them — it derives direction from total-byte deltas between
		// polls, which doesn't misreport idle connections.
		pi.Receiving = snap.DownRate > 0
		pi.Sending = snap.UpRate > 0
		out = append(out, pi)
	}
	return out, nil
}

// GlobalStats returns aggregate download/upload rates across all active torrents.
// Snapshot taken under the streamer lock; safe to poll from a handler.
func (s *Streamer) GlobalStats() GlobalRate {
	s.mu.Lock()
	defer s.mu.Unlock()
	g := GlobalRate{ActiveTorrents: len(s.active)}
	now := time.Now()
	for _, e := range s.active {
		dn, up := sampleRateLocked(e, now)
		g.DownRate += dn
		g.UpRate += up
	}
	return g
}

// sampleRateLocked returns the entry's per-second rates, reading the anacrolix
// counters only when the shared sample is due (see entry.sampleRate). Caller
// holds s.mu.
func sampleRateLocked(e *entry, now time.Time) (downRate, upRate int64) {
	return e.sampleRate(now, func() (int64, int64) {
		st := e.t.Stats()
		return st.BytesReadData.Int64(), st.BytesWrittenData.Int64()
	})
}
