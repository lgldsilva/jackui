package streamer

import (
	"time"

	"github.com/anacrolix/torrent"
)

// entry is the internal bookkeeping for one active torrent.
type entry struct {
	t          *torrent.Torrent
	twin       *torrent.Torrent // control mirror only, guarded by s.mu
	twinRetry  packRetry        // failed mount validation for this handle, guarded by s.mu
	lastAccess time.Time
	resolvedAt time.Time // last registration by previews alone, zero once in foreground use
	// Rate sampling: anacrolix only exposes cumulative byte counters, so we cache the
	// previous sample and compute per-second rates from the delta between samples.
	// downRate/upRate hold the last computed rates, shared by every reader (see
	// sampleRate).
	lastBytesRead    int64
	lastBytesWritten int64
	lastSampleAt     time.Time
	downRate         int64
	upRate           int64
	idle             idleClock // since when each rate is 0 (swarm_state.go)
	// paused tracks the soft-pause state. anacrolix has no native Pause; we
	// model it by setting MaxEstablishedConns to 0 so no new peers connect.
	paused bool
	// peerLimit is the connection limit a client chose (SetPeerLimit); 0 = the
	// configured one.
	peerLimit int
	// priority is the user-facing label ("low" | "normal" | "high"). Applied to
	// every wanted file via File.SetPriority on transitions.
	priority string
	// wholeWanted is the handle DownloadAll was applied to (SetWholeWanted). A
	// handle, not a flag: a re-add under a new one starts with nothing wanted.
	wholeWanted *torrent.Torrent
	limits      entryLimits // the torrent's own rate limits (torrent_limits.go)
	// viewers counts open player sessions watching this torrent (a "lease"). A
	// stream-only torrent with no viewers is ephemeral and should stop seeding
	// instead of lingering until the idle reaper. While viewers > 0 the torrent
	// survives — so closing one of several browsers doesn't kill the others.
	viewers int
	// viewerOwners splits viewers by lease owner (user + optional playback id,
	// see AcquireViewerFor) so one client's release — or a duplicate/forged
	// release — can't consume another client's lease. Legacy owner-less
	// acquires (AcquireViewer) only touch the viewers total.
	viewerOwners map[string]int
	// leaseAt is when the viewer lease was last ACQUIRED or renewed by a real
	// read (AcquireViewer / trackingReader.bumpAccess). The frontend releases
	// the lease when the player closes; a client that dies without sending the
	// release leaves viewers > 0, so the idle reaper trusts the lease only for
	// ViewerLeaseTTL past this stamp.
	leaseAt time.Time
	// releasedAt is when the LAST viewer lease was released — the arm point
	// of dropTimer and the release anchor of the grace window: the full
	// stopAfter() always runs after the last viewer leaves, even when the
	// torrent was already read-idle longer than the window (a paused
	// player). Do NOT confuse it with lastAccess, which keeps feeding the
	// idle reaper, the LRU eviction order and the on-disk mtime stamps.
	// Guarded by s.mu. Zero = no release recorded.
	releasedAt time.Time
	// dropTimer is the pending grace timer scheduled when the LAST viewer of a
	// stream-only torrent leaves (ReleaseViewerFor). Its callback re-arms
	// itself past stopAfter() (the read guard is its floor), so the drop lands
	// once nothing has accessed the torrent for that long; AcquireViewer
	// cancels it, so a quick reopen — or React StrictMode's
	// mount→unmount→mount in dev — doesn't tear the torrent down mid-playback.
	dropTimer *time.Timer
	// dropGen is the grace-timer generation: bumped on every (re)arm and on
	// every invalidation. A callback carries the generation it was armed with
	// and bails when it no longer matches — Timer.Stop does not reach a
	// callback that already fired and is waiting on s.mu.
	dropGen uint64
	// seedPersisted is set once the entry's seed record was written, so the
	// gc tick does not upsert it again every minute (tickSeeds).
	seedPersisted bool
	// stampedAt is the last use already written to the cache entry's mtime
	// while the torrent was open (stampReads).
	stampedAt time.Time
	// noDataTicks counts gc ticks in a row this seed-tracker torrent showed no
	// data; ghost is set once it reached ghostTicks (see tickSeeds).
	noDataTicks int
	ghost       bool
}

// FileInfo is the JSON-friendly view of a file inside a torrent.
type FileInfo struct {
	Index      int     `json:"index"`
	Path       string  `json:"path"`
	Size       int64   `json:"size"`
	IsVideo    bool    `json:"isVideo"`
	Downloaded int64   `json:"downloaded"`
	Progress   float64 `json:"progress"` // 0..1
	Priority   string  `json:"priority"` // none|low|normal|high
}

// TorrentInfo is the JSON-friendly view returned to the frontend.
type TorrentInfo struct {
	InfoHash    string     `json:"infoHash"`
	Name        string     `json:"name"`
	TotalSize   int64      `json:"totalSize"`
	Files       []FileInfo `json:"files"`
	ActivePeers int        `json:"activePeers"`
	Peers       int        `json:"peers"`
	Seeders     int        `json:"seeders"`
	DownRate    int64      `json:"downRate"` // bytes/sec, sampled between polls
	UpRate      int64      `json:"upRate"`   // bytes/sec, sampled between polls
	// Cumulative payload byte counters. BytesDownloaded is the completed bytes of
	// the selected pieces; BytesUploaded is what we've served this SESSION (the
	// anacrolix counter resets when the torrent is re-added — e.g. after a restart).
	BytesDownloaded int64   `json:"bytesDownloaded"`
	BytesUploaded   int64   `json:"bytesUploaded"`
	Progress        float64 `json:"progress"`
	PrimaryFile     int     `json:"primaryFile"` // suggested video file index
	// Status is one of "downloading", "paused", "seeding", "complete"; the
	// details of a finished torrent that is not loaded say "inactive".
	// Surfaced for the Transmission-style downloads UI.
	Status string `json:"status,omitempty"`
	// Priority is the user-set piece priority ("low" | "normal" | "high"); empty
	// when the user has not changed it from the anacrolix default.
	Priority string   `json:"priority,omitempty"`
	Trackers []string `json:"trackers,omitempty"`
}

// GlobalRate aggregates download/upload rates across all active torrents.
type GlobalRate struct {
	DownRate       int64 `json:"downRate"`
	UpRate         int64 `json:"upRate"`
	ActiveTorrents int   `json:"activeTorrents"`
}

// PeerInfo is the JSON-friendly view of one connected peer, for the downloads
// "Peers" panel. Receiving/Sending are rate-inferred legacy booleans (the
// anacrolix lib doesn't export choke/interest); the inspector UI does not use
// them — it derives direction from total-byte deltas between polls. No
// encryption is ever claimed: the lib only exposes a preference.
type PeerInfo struct {
	Addr         string  `json:"addr"`
	Client       string  `json:"client,omitempty"`
	Network      string  `json:"network,omitempty"` // "tcp" | "utp" | ...
	Availability float64 `json:"availability"`      // 0..1 fraction of pieces the peer has
	DownRate     int64   `json:"downRate"`          // bytes/s we receive from this peer
	UpRate       int64   `json:"upRate"`            // bytes/s we send to this peer
	Downloaded   int64   `json:"downloaded"`        // data bytes read from this peer
	Uploaded     int64   `json:"uploaded"`          // data bytes written to this peer
	IsSeeder     bool    `json:"isSeeder"`          // peer reports all pieces
	Receiving    bool    `json:"receiving"`         // inferred: downRate > 0
	Sending      bool    `json:"sending"`           // inferred: upRate > 0
}
