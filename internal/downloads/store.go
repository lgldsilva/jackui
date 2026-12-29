// Package downloads persists per-user background downloads — full-file
// torrent transfers that run to completion regardless of player activity.
//
// Unlike streaming (where pieces are evicted under LRU pressure once the user
// stops watching), a queued download keeps its torrent alive until every byte
// is on disk. Status transitions are durable so the worker can resume across
// process restarts.
package downloads

import (
	"context"
	"database/sql"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/lgldsilva/jackui/internal/dbutil"
)

// Status is the lifecycle of a Download row. The scheduler promotes rows from
// `queued`→`downloading` up to the active limit; the worker acts on rows in
// `downloading`; the rest are terminal or user-paused.
const (
	StatusQueued      = "queued"
	StatusDownloading = "downloading"
	// StatusMoving is the post-download phase: every byte is on disk and the
	// worker is relocating the file(s) from the streaming cache into their final
	// home (downloadDir / *arr SharedDir). It runs OFF the tick loop in its own
	// goroutine, so a slow cross-filesystem copy doesn't freeze other downloads,
	// and it's durable: a `moving` row left behind by a restart is re-dispatched
	// on boot (registerExistingDownloads), since the idempotent move can re-run.
	StatusMoving    = "moving"
	StatusCompleted = "completed"
	StatusFailed    = "failed"
	StatusPaused    = "paused"
)

// Priority drives queue scheduling. Aligned with the streamer's piece-priority
// labels (low/normal/high) so the UI dropdown is shared.
const (
	PriorityHigh   = "high"
	PriorityNormal = "normal"
	PriorityLow    = "low"
)

// FileIndex sentinels. Non-negative values address one concrete file inside
// the torrent; negatives select a resolution strategy:
//
//   - FileIndexAuto (-1): "pick the best file" — the JackUI UI's single-file /
//     streaming path (handlers/downloads.go) when no concrete file is chosen;
//     the worker resolves it to a real index after metadata and persists it via
//     SetFileIndex.
//   - FileIndexWholeTorrent (-2): download the ENTIRE torrent as ONE queue
//     item (t.DownloadAll, aggregate progress, completion moves every file).
//     Created by the Transmission RPC shim (Sonarr/Radarr expect the whole
//     release on disk so they can import every file in a multi-file/season pack), the watch folder and the
//     watchlist auto-download.
//
// A sentinel (instead of a new whole_torrent column) keeps the
// UNIQUE(user_id, info_hash, file_index) constraint doing the dedupe work for
// free — exactly one whole-torrent row per (user, torrent) — and every store
// query that already keys on file_index (GetByKey, GetCompletedPath, Create's
// idempotent re-queue) works unchanged.
const (
	FileIndexAuto         = -1
	FileIndexWholeTorrent = -2
)

// SourceArr marks a download created via the Transmission RPC shim (the *arr
// apps). Used to scope the auto-promote-to-Downloads behavior to *arr downloads,
// leaving JackUI UI downloads untouched.
const SourceArr = "arr"

// SourceWatchlist marks a download a watchlist queued by itself. Everything
// treats it like one its owner added, except collapseSingleFile.
const SourceWatchlist = "watchlist"

const errInvalidStatus = "invalid status: %s"
const errInvalidPriority = "invalid priority: %s"

// ListFilter groups optional filtering / sorting params for ListFiltered and ListFilteredAll.
// Empty fields are ignored. UserID is for per-user queries; UserIDFilter is for admin
// cross-user filtering.
type ListFilter struct {
	UserID       int
	Status       string
	Tracker      string
	Category     string
	Search       string
	SortCol      string // "created_at" (default), "name", "size", "progress", "status", "tracker", "category"
	SortDir      string // "desc" (default) or "asc"
	UserIDFilter string // admin-only: filter by user ID string
}

// Download is one tracked background transfer.
type Download struct {
	ID              int        `json:"id"`
	UserID          int        `json:"userId"`
	Username        string     `json:"username,omitempty"` // populated only for admin listing
	InfoHash        string     `json:"infoHash"`
	FileIndex       int        `json:"fileIndex"`
	FilePath        string     `json:"filePath"`
	FileSize        int64      `json:"fileSize"`
	Name            string     `json:"name"`
	Magnet          string     `json:"magnet"`
	Tracker         string     `json:"tracker,omitempty"`
	Category        string     `json:"category,omitempty"`
	Status          string     `json:"status"`
	BytesDownloaded int64      `json:"bytesDownloaded"`
	Progress        float64    `json:"progress"`
	DownRate        int64      `json:"downRate,omitempty"`      // bytes/sec, populated by handler
	UpRate          int64      `json:"upRate,omitempty"`        // bytes/sec, populated by handler (seeding)
	BytesUploaded   int64      `json:"bytesUploaded,omitempty"` // cumulative bytes served this session, populated by handler
	Seeders         int        `json:"seeders,omitempty"`       // live swarm seeders, populated by handler
	ETA             int        `json:"eta,omitempty"`           // remaining seconds, populated by handler
	StartedAt       *time.Time `json:"startedAt"`
	CompletedAt     *time.Time `json:"completedAt"`
	Error           string     `json:"error"`
	CreatedAt       time.Time  `json:"createdAt"`
	// Promoted is true when the file has been moved outside the download dir (computed, not stored).
	Promoted bool `json:"promoted,omitempty"`
	// Queue scheduling fields.
	Priority      string     `json:"priority"`                // high/normal/low
	Stalls        int        `json:"stalls,omitempty"`        // times demoted for no-seed
	QueuedSince   *time.Time `json:"queuedSince,omitempty"`   // base for fair ordering + aging
	QueuePosition int        `json:"queuePosition,omitempty"` // 1-based rank among the user's queued rows (computed by handler)
	// Source rotation (Phase 2): the magnet currently active when it differs from
	// the original (an alternative source). Empty = downloading the original.
	ActiveMagnet string `json:"activeMagnet,omitempty"`
	// Origin of the download: SourceArr when created via the Transmission RPC shim
	// (Sonarr/Radarr/Prowlarr), SourceWatchlist for a watchlist auto-download,
	// empty for the JackUI UI. SourceArr drives auto-promote.
	Source string `json:"source,omitempty"`
	// Chosen destination (download-to-bulk). DestBase is a writable destination the
	// user picked (a mount or promote dir, validated at create against the user's
	// allowed destinations); DestSubdir is an optional subfolder under it. Empty
	// DestBase → the default downloadDir[/username]. The worker's completionBaseDir
	// prefers these when set.
	DestBase   string `json:"destBase,omitempty"`
	DestSubdir string `json:"destSubdir,omitempty"`
	// CompletionDest is the per-torrent destination dir frozen at metadata-resolve
	// (completionBaseDir + sanitized name). Empty until resolved / for legacy rows.
	CompletionDest string `json:"completionDest,omitempty"`
	// Linked is true when this completed row points at a PRE-EXISTING file it
	// adopted (cross-torrent dedup #23) instead of bytes it downloaded itself.
	Linked bool `json:"linked,omitempty"`
	// SeedStoppedAt is set when the user explicitly stops seeding this completed
	// row. autoSeedCompleted skips stopped rows on boot so a removed torrent does
	// not resurrect after restart.
	SeedStoppedAt *time.Time `json:"seedStoppedAt,omitempty"`
	// KeepSeeding marks a completed row seeded from a copy outside the download
	// tree (CreateSeedingFromFile, e.g. a Drive publication): it is pinned and
	// re-seeded at boot like a seed-tracker torrent, whatever its trackers.
	KeepSeeding bool `json:"keepSeeding,omitempty"`
	// SeedAfter keeps a completed row seeding (pinned, re-seeded at boot)
	// whatever its trackers, until the user stops or archives it: a watch
	// folder _seed drop (migration 0035). Unlike KeepSeeding the file lives
	// in the download tree, so promote/orphan rescue treat it as usual.
	SeedAfter bool `json:"seedAfter,omitempty"`
	// ArchivedAt is set while the user keeps the row archived: every torrent
	// activity stops (no download, no seed) but the row and its files stay, to
	// resume exactly where it was on unarchive. Status is never touched; the
	// worker, scheduler and boot seeding simply treat an archived row as
	// inactive (see store_archive.go).
	ArchivedAt *time.Time `json:"archivedAt"`
	// DisplayState is the torrent's state for the UI (state.go), the same on
	// every row of the torrent. Computed by GET /api/downloads, not stored.
	DisplayState State `json:"displayState,omitempty"`
	// TorrentStats is set on one row of each torrent (torrent_stats.go).
	// Computed by GET /api/downloads, not stored.
	TorrentStats *TorrentStats `json:"torrentStats,omitempty"`
}

// Archived reports whether the row is archived (inactive until unarchived).
func (d Download) Archived() bool { return d.ArchivedAt != nil }

// IsWholeTorrent reports whether this row downloads the entire torrent as one
// item (FileIndexWholeTorrent sentinel) rather than a single file.
func (d Download) IsWholeTorrent() bool {
	return d.FileIndex == FileIndexWholeTorrent
}

// EffectiveMagnet returns the magnet the worker should download: the active
// alternative source when set, otherwise the original.
func (d Download) EffectiveMagnet() string {
	if d.ActiveMagnet != "" {
		return d.ActiveMagnet
	}
	return d.Magnet
}

// SeedSource returns the source to (re)activate a COMPLETED download for
// seeding. It prefers a bare info_hash magnet so the streamer resolves the
// torrent from its CACHED metainfo and seeds the on-disk data in place, instead
// of re-fetching the original indexer .torrent URL — an ephemeral Jackett/proxy
// link that 404s once its token expires (the "auto-seed failed: .torrent URL
// returned 404" log). The bare magnet is just the lookup key: the cached
// metainfo carries the full announce list, so the seed still reaches the
// tracker. Falls back to the stored source when the info_hash is unknown.
func (d Download) SeedSource() string {
	if d.InfoHash != "" {
		return "magnet:?xt=urn:btih:" + d.InfoHash
	}
	return d.EffectiveMagnet()
}

type Store struct {
	db      *dbutil.DB
	missing missingFiles // written by the worker's missing-files sweep
	// limitsHook is set once at start (OnLimitsChange).
	limitsHook func(infoHash string)
}

// New wires the downloads store onto the shared Postgres pool. Schema is applied
// centrally (internal/db migrations).
func New(pool *sql.DB) (*Store, error) {
	return &Store{db: dbutil.Wrap(pool)}, nil
}

// Close is a no-op: the shared pool's lifecycle is owned by main.

// UserStats aggregates the user's download history for the stats endpoint.
func (s *Store) UserStats(ctx context.Context, userID int) (total, completed int, bytes int64, err error) {
	row := s.db.QueryRowContext(ctx, `
		SELECT COUNT(*),
		       COALESCE(SUM(CASE WHEN status=? THEN 1 ELSE 0 END), 0),
		       COALESCE(SUM(bytes_downloaded), 0)
		FROM downloads WHERE user_id=?
	`, StatusCompleted, userID)
	err = row.Scan(&total, &completed, &bytes)
	return total, completed, bytes, err
}

// Get returns one download owned by userID.
func (s *Store) Get(ctx context.Context, userID, id int) (*Download, error) {
	// Publication admission re-reads the source in its own transaction.
	// Keep that row stable through the journal write.
	if tx, ok := dbutil.ReaderFrom(ctx, s.db).(*dbutil.Tx); ok {
		return scanRow(tx.QueryRowContext(ctx, dlSelect+"WHERE id=? AND user_id=? FOR SHARE", id, userID))
	}
	return s.getWith(ctx, s.db, userID, id)
}

// getWith reads a row through `x`. Add passes the open Tx so a batch's
// idempotency read sees rows inserted earlier in the SAME transaction — reading
// off s.db (a separate connection) wouldn't see those uncommitted writes.
func (s *Store) getWith(ctx context.Context, x execer, userID, id int) (*Download, error) {
	row := x.QueryRowContext(ctx, dlSelect+"WHERE id=? AND user_id=?", id, userID)
	return scanRow(row)
}

// GetByKey looks up a download by its uniqueness tuple. Used by Create() to
// dedupe and by the worker when reconciling state.
func (s *Store) GetByKey(ctx context.Context, userID int, infoHash string, fileIndex int) (*Download, error) {
	return s.getByKeyWith(ctx, s.db, userID, infoHash, fileIndex)
}

const sqlByKey = dlSelect + "WHERE user_id=? AND info_hash IN (?, ?) AND file_index=? ORDER BY id LIMIT 1"

// getByKeyWith is GetByKey through an explicit execer (see getWith for why).
func (s *Store) getByKeyWith(ctx context.Context, x execer, userID int, infoHash string, fileIndex int) (*Download, error) {
	lower, upper := hashSpellings(infoHash)
	row := x.QueryRowContext(ctx, sqlByKey, userID, lower, upper, fileIndex) // NOSONAR: go:S2077 — compile-time constant query, every value is a bind parameter
	return scanRow(row)
}

// hashSpellings returns the two spellings an info hash may be stored under:
// inserts write the first, rows from before that rule may have the second, and
// one torrent may have rows of both. A condition naming both, unlike
// lower(info_hash), can use the indexes. Rows are read back in lower case.
func hashSpellings(infoHash string) (lower, upper string) {
	return strings.ToLower(infoHash), strings.ToUpper(infoHash)
}

// completedPathSQL is a static query (no concatenation) so Sonar/security
// scanners do not flag dynamic SQL. user-scoped vs any-owner are two fixed forms.
const (
	sqlCompletedPathForUser = `
		SELECT file_path FROM downloads
		WHERE info_hash IN (?, ?) AND file_index=? AND status='completed' AND file_path != ''
		  AND user_id=?
		LIMIT 1`
	sqlCompletedPathAny = `
		SELECT file_path FROM downloads
		WHERE info_hash IN (?, ?) AND file_index=? AND status='completed' AND file_path != ''
		LIMIT 1`
	sqlCompletedWholeForUser = `
		SELECT file_path, name FROM downloads
		WHERE info_hash IN (?, ?) AND file_index=? AND status='completed' AND file_path != ''
		  AND user_id=?
		LIMIT 1`
	sqlCompletedWholeAny = `
		SELECT file_path, name FROM downloads
		WHERE info_hash IN (?, ?) AND file_index=? AND status='completed' AND file_path != ''
		LIMIT 1`
)

// GetCompletedPath returns the on-disk path of a completed download file.
// userID scopes the lookup to that owner (multi-tenant isolation). Pass
// userID < 0 only for trusted internal callers (streamer FilePathResolver /
// re-seed) that must resolve any owner's completed row by hash.
func (s *Store) GetCompletedPath(ctx context.Context, infoHash string, fileIndex int, userID int) (string, error) {
	if s == nil {
		return "", nil
	}
	var filePath string
	var err error
	lower, upper := hashSpellings(infoHash)
	if userID >= 0 {
		err = s.db.QueryRowContext(ctx, sqlCompletedPathForUser, lower, upper, fileIndex, userID).Scan(&filePath)
	} else {
		err = s.db.QueryRowContext(ctx, sqlCompletedPathAny, lower, upper, fileIndex).Scan(&filePath)
	}
	if err == sql.ErrNoRows {
		return "", nil
	}
	if err != nil {
		return "", err
	}
	return filePath, nil
}

// resolveWholeTorrentFile maps a torrent-relative path into the moved tree
// under destDir, mirroring wholeTorrentDest (the move that produced the tree).
// Traversal attempts, paths escaping destDir and entries missing from disk all
// resolve to "" — the caller falls back to the streamer.
func resolveWholeTorrentFile(destDir, torrentName, relPath string) string {
	dst := wholeTorrentFilePath(destDir, torrentName, relPath)
	if dst == "" {
		return ""
	}
	if st, err := os.Stat(dst); err != nil || st.IsDir() {
		return ""
	}
	return dst
}

// wholeTorrentFilePath is resolveWholeTorrentFile without looking at the disk.
func wholeTorrentFilePath(destDir, torrentName, relPath string) string {
	dst, err := wholeTorrentDest(destDir, torrentName, relPath)
	if err != nil {
		return ""
	}
	rel, err := filepath.Rel(destDir, dst)
	if err != nil || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
		return ""
	}
	return dst
}

const dlColumns = `id, user_id, info_hash, file_index, file_path, file_size, name, magnet,
	tracker, category, status, bytes_downloaded,
	started_at, completed_at, error, created_at,
	COALESCE(priority, 'normal'), COALESCE(stalls, 0), queued_since,
	COALESCE(active_magnet, ''), COALESCE(source, ''),
	COALESCE(dest_base, ''), COALESCE(dest_subdir, ''),
	COALESCE(completion_dest, ''), COALESCE(linked, 0),
	seed_stopped_at, keep_seeding, archived_at, seed_after`

const dlSelect = `SELECT ` + dlColumns + ` FROM downloads `

// HashSetForUser returns all info_hashes (lower case) the user has in the
// downloads table as a set. Used by the search handler to enrich SearchResult with isDownloaded
// in a single query. includeAll=true returns hashes from all users
// (admin "all=1"). Includes any status (queued/downloading/completed/failed) —
// once the user started it, "already downloaded this" keeps applying to the UI
// filter.
func (s *Store) HashSetForUser(ctx context.Context, userID int, includeAll bool) (map[string]bool, error) {
	if s == nil {
		return map[string]bool{}, nil
	}
	q := `SELECT DISTINCT lower(info_hash) FROM downloads WHERE info_hash != ''`
	args := []any{}
	if !includeAll {
		q += ` AND user_id = ?`
		args = append(args, userID)
	}
	rows, err := s.db.QueryContext(ctx, q, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	set := map[string]bool{}
	for rows.Next() {
		var h string
		if rows.Scan(&h) == nil && h != "" {
			set[h] = true
		}
	}
	return set, rows.Err()
}

// FindByPathPrefix returns the downloads whose file_path equals absPath or
// lives under it (when absPath is a directory). Used to remove the torrent(s)
// linked to a local file/folder when it's deleted from "Meus downloads".
// Filtering happens in Go to avoid LIKE-escaping issues with special chars in
// paths; the downloads table is small.
func (s *Store) FindByPathPrefix(ctx context.Context, absPath string) ([]Download, error) {
	if s == nil || absPath == "" {
		return nil, nil
	}
	rows, err := s.db.QueryContext(ctx, dlSelect+"WHERE file_path != ''")
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	all, err := scanSlice(rows)
	if err != nil {
		return nil, err
	}
	prefix := strings.TrimRight(absPath, "/") + "/"
	out := make([]Download, 0)
	for _, d := range all {
		if d.FilePath == absPath || strings.HasPrefix(d.FilePath, prefix) {
			out = append(out, d)
		}
	}
	return out, nil
}
