// Package library persists per-user metadata about every torrent the user has streamed.
// Stores the magnet URI so we can re-play from disk-cached pieces after restart,
// and tracks resume position so the player can seek to where the user left off.
package library

import (
	"context"
	"database/sql"
	"errors"
	"strconv"
	"strings"
	"time"

	"github.com/lgldsilva/jackui/internal/dbutil"
)

const sqlAndUserID = " AND user_id = ?"

// MagnetPrefix is the canonical magnet scheme prefix — reconstructed for
// progress-only upserts that don't carry a real magnet (issue #201).
const MagnetPrefix = "magnet:?xt=urn:btih:"

// ErrNotFound is returned when the library entry does not exist or is not
// owned by the caller. Handlers map it to HTTP 404 (sweep e2e 2026-11-06).
var ErrNotFound = errors.New("entry not found or not owned")

// The two sessions share one row per (user, info_hash), so every upsert carries
// these rules. An incognito write never touches a normal row; a normal write
// takes over an incognito one without inheriting what was watched in it.
const (
	incognitoMayWrite = `(library.incognito = 1 OR excluded.incognito = 0)`
	leavingIncognito  = `library.incognito > excluded.incognito`
)

// UpsertInput groups the parameters for Upsert.
type UpsertInput struct {
	UserID      int
	InfoHash    string
	Magnet      string
	Name        string
	PrimaryFile int
	TotalSize   int64
	Kind        string
	Incognito   bool
}

// Entry is one row in the library — a torrent the user has touched.
type Entry struct {
	ID               int    `json:"id"`
	UserID           int    `json:"userId"`
	InfoHash         string `json:"infoHash"`
	Magnet           string `json:"magnet"`
	Name             string `json:"name"`
	PrimaryFileIndex int    `json:"primaryFileIndex"`
	// LastFileIndex is the file the user actually last watched (for multi-file
	// torrents / season packs). -1 = never tracked → fall back to primary.
	LastFileIndex   int     `json:"lastFileIndex"`
	TotalSize       int64   `json:"totalSize"`
	ResumeSeconds   float64 `json:"resumeSeconds"`
	DurationSeconds float64 `json:"durationSeconds"`
	Kind            string  `json:"kind"` // "video" | "audio" | ""
	// Watched mirrors the latest progress heartbeat: position ≥ 90% of the
	// duration. Rewatching from the start clears it (issue #201).
	Watched      bool      `json:"watched"`
	LastPlayedAt time.Time `json:"lastPlayedAt"`
	AddedAt      time.Time `json:"addedAt"`
}

type Store struct {
	db *dbutil.DB
}

// New wires the library store onto the shared Postgres pool. Schema is applied
// centrally (internal/db migrations).
func New(pool *sql.DB) (*Store, error) {
	return &Store{db: dbutil.Wrap(pool)}, nil
}

// Close is a no-op: the shared pool's lifecycle is owned by main.

// DismissRecommendation records that the user wants to never see this recommended
// title again. Idempotent: re-dismissing the same (kind, tmdb_id) is a no-op
// (PRIMARY KEY conflict is ignored). Scoped per user. kind is "movie" | "tv".
func (s *Store) DismissRecommendation(ctx context.Context, userID int, kind string, tmdbID int) error {
	if s == nil {
		return nil
	}
	if kind == "" || tmdbID <= 0 {
		return errors.New("kind and tmdbId are required")
	}
	_, err := s.db.ExecContext(ctx, `
		INSERT INTO rec_dismissed(user_id, kind, tmdb_id)
		VALUES(?, ?, ?)
		ON CONFLICT(user_id, kind, tmdb_id) DO NOTHING
	`, userID, kind, tmdbID)
	return err
}

// DismissedRecommendations returns the user's dismissed recommendations as a set
// keyed by "kind:tmdbID" (e.g. "movie:603"). Used by the generator to exclude
// them from both the seed and the result list. Empty map when none / nil store.
func (s *Store) DismissedRecommendations(ctx context.Context, userID int) (map[string]bool, error) {
	set := map[string]bool{}
	if s == nil {
		return set, nil
	}
	rows, err := s.db.QueryContext(ctx, `SELECT kind, tmdb_id FROM rec_dismissed WHERE user_id = ?`, userID)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	for rows.Next() {
		var kind string
		var id int
		if rows.Scan(&kind, &id) == nil && kind != "" && id > 0 {
			set[DismissKey(kind, id)] = true
		}
	}
	return set, rows.Err()
}

// DismissKey builds the canonical set key for a dismissed recommendation so the
// store and the generator agree on the identity (kind + tmdbID).
func DismissKey(kind string, tmdbID int) string {
	return kind + ":" + strconv.Itoa(tmdbID)
}

// Upsert inserts a fresh row OR updates an existing (user, info_hash) tuple,
// refreshing last_played_at to now. Used on every /stream/add call.
// When incognito=true the row is written with incognito=1 so it is excluded from
// normal queries and deleted when the user ends their incognito session. A title
// the normal session already tracks is left exactly as it is, and the result is
// a nil entry: flagging it would hide it and the cleanup would then delete it,
// and handing out its ID would let the incognito session overwrite its progress.
func (s *Store) Upsert(ctx context.Context, in UpsertInput) (*Entry, error) {
	if in.InfoHash == "" || in.Magnet == "" {
		return nil, errors.New("info_hash and magnet are required")
	}
	incognitoVal := 0
	if in.Incognito {
		incognitoVal = 1
	}
	res, err := s.db.ExecContext(ctx, `
		INSERT INTO library(user_id, info_hash, magnet, name, primary_file_index, total_size, kind, incognito, last_played_at)
		VALUES(?, ?, ?, ?, ?, ?, ?, ?, CURRENT_TIMESTAMP)
		ON CONFLICT(user_id, info_hash) DO UPDATE SET
			magnet             = excluded.magnet,
			name               = excluded.name,
			primary_file_index = excluded.primary_file_index,
			total_size         = excluded.total_size,
			kind               = CASE WHEN excluded.kind != '' OR `+leavingIncognito+` THEN excluded.kind ELSE library.kind END,
			resume_seconds     = CASE WHEN `+leavingIncognito+` THEN 0 ELSE library.resume_seconds END,
			duration_seconds   = CASE WHEN `+leavingIncognito+` THEN 0 ELSE library.duration_seconds END,
			last_file_index    = CASE WHEN `+leavingIncognito+` THEN -1 ELSE library.last_file_index END,
			watched            = CASE WHEN `+leavingIncognito+` THEN 0 ELSE library.watched END,
			added_at           = CASE WHEN `+leavingIncognito+` THEN CURRENT_TIMESTAMP ELSE library.added_at END,
			incognito          = excluded.incognito,
			last_played_at     = CURRENT_TIMESTAMP
		WHERE `+incognitoMayWrite+`
	`, in.UserID, in.InfoHash, in.Magnet, in.Name, in.PrimaryFile, in.TotalSize, in.Kind, incognitoVal)
	if err != nil {
		return nil, err
	}
	if n, err := res.RowsAffected(); err != nil || n == 0 {
		return nil, err
	}
	return s.GetByHash(ctx, in.UserID, in.InfoHash)
}

// DeleteIncognito removes all incognito-flagged entries for a user.
// Called when the user ends their incognito session (logout or toggle-off).
func (s *Store) DeleteIncognito(ctx context.Context, userID int) error {
	if s == nil {
		return nil
	}
	_, err := s.db.ExecContext(ctx, `DELETE FROM library WHERE user_id = ? AND incognito = 1`, userID)
	return err
}

// DeleteAllIncognito removes every incognito-flagged entry across all users.
// Called once at startup: after a restart the in-memory heartbeat map (which
// the reaper relies on) is empty, so any incognito row left in the DB is
// orphaned and would persist forever — defeating the purpose of incognito.
func (s *Store) DeleteAllIncognito(ctx context.Context) error {
	if s == nil {
		return nil
	}
	_, err := s.db.ExecContext(ctx, `DELETE FROM library WHERE incognito = 1`)
	return err
}

// GetByHash returns the user's library entry for a given info_hash (if any).
// Incognito entries are returned regardless — callers need the entry ID for resume updates.
func (s *Store) GetByHash(ctx context.Context, userID int, infoHash string) (*Entry, error) {
	row := s.db.QueryRowContext(ctx, `
		SELECT id, user_id, info_hash, magnet, name, primary_file_index, last_file_index, total_size,
		       resume_seconds, duration_seconds, kind, watched, last_played_at, added_at
		FROM library WHERE user_id = ? AND info_hash = ?
	`, userID, infoHash)
	return scanEntry(row)
}

// GetByHashPublic is like GetByHash but filters out incognito entries.
// Used by endpoints that expose data to the user's UI.
func (s *Store) GetByHashPublic(ctx context.Context, userID int, infoHash string) (*Entry, error) {
	row := s.db.QueryRowContext(ctx, `
		SELECT id, user_id, info_hash, magnet, name, primary_file_index, last_file_index, total_size,
		       resume_seconds, duration_seconds, kind, watched, last_played_at, added_at
		FROM library WHERE user_id = ? AND info_hash = ? AND incognito = 0
	`, userID, infoHash)
	return scanEntry(row)
}

// GetByID returns one entry, optionally bypassing user check (admin).
func (s *Store) GetByID(ctx context.Context, id int, userID int, includeAll bool) (*Entry, error) {
	q := `
		SELECT id, user_id, info_hash, magnet, name, primary_file_index, last_file_index, total_size,
		       resume_seconds, duration_seconds, kind, watched, last_played_at, added_at
		FROM library WHERE id = ?`
	args := []any{id}
	if !includeAll {
		q += sqlAndUserID
		args = append(args, userID)
	}
	return scanEntry(s.db.QueryRowContext(ctx, q, args...))
}

// List returns the user's library, ordered by most recently played first.
// includeAll lets admin see everyone.
func (s *Store) List(ctx context.Context, userID int, includeAll bool, limit int) ([]Entry, error) {
	q := `
		SELECT id, user_id, info_hash, magnet, name, primary_file_index, last_file_index, total_size,
		       resume_seconds, duration_seconds, kind, watched, last_played_at, added_at
		FROM library
		WHERE incognito = 0`
	args := []any{}
	if !includeAll {
		q += " AND user_id = ?"
		args = append(args, userID)
	}
	q += " ORDER BY last_played_at DESC"
	if limit > 0 {
		q += " LIMIT ?"
		args = append(args, limit)
	}
	rows, err := s.db.QueryContext(ctx, q, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []Entry{}
	for rows.Next() {
		e, err := scanEntryRows(rows)
		if err != nil {
			continue
		}
		out = append(out, *e)
	}
	return out, rows.Err()
}

// PrimaryFileLookup is the contract a one-shot migration needs from any
// metadata source: given an info_hash, return the primary file index (or
// false when no snapshot exists).
type PrimaryFileLookup func(infoHash string) (primaryFile int, ok bool)

// RefreshStalePrimary scans library rows whose primary_file_index is still 0
// (the column default — almost always means "never had a real pickPrimaryFile
// computed against the latest code") and refreshes them from the supplied
// lookup. Returns the number of rows updated.
//
// Why this exists: before pickPrimaryFile learned to skip featurettes/extras,
// every series-pack entry got primary_file_index=0 — a file that's commonly
// "Featurettes/.../Behind The Scenes.mkv" sorted to the start of the torrent.
// That stale 0 then leaked through LibraryPage into the player, which
// happily streamed the wrong file. A one-shot startup migration cures all
// pre-fix rows without forcing the user to re-add anything.
//
// Only positive lookups (primaryFile > 0) update anything — keeps audio-only
// torrents where pickPrimaryFile returns -1 untouched, since 0 may be the
// correct "first track" choice for those.
func (s *Store) RefreshStalePrimary(ctx context.Context, lookup PrimaryFileLookup) (int, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT id, info_hash FROM library WHERE primary_file_index = 0`)
	if err != nil {
		return 0, err
	}
	type stale struct {
		id   int
		hash string
	}
	var todo []stale
	for rows.Next() {
		var st stale
		if err := rows.Scan(&st.id, &st.hash); err != nil {
			_ = rows.Close()
			return 0, err
		}
		todo = append(todo, st)
	}
	if err := rows.Err(); err != nil {
		return 0, err
	}
	_ = rows.Close()
	updated := 0
	for _, st := range todo {
		pf, ok := lookup(st.hash)
		if !ok || pf <= 0 {
			continue
		}
		if _, err := s.db.ExecContext(ctx, `UPDATE library SET primary_file_index = ? WHERE id = ?`, pf, st.id); err != nil {
			return updated, err
		}
		updated++
	}
	return updated, nil
}

// ResumeInput groups the parameters for UpdateResume.
type ResumeInput struct {
	ID, UserID int
	// Position and Duration are in seconds; a Duration of 0 keeps the stored one.
	Position, Duration float64
	FileIndex          int  // -1 means "unknown, keep current"
	IncludeAll         bool // admin: any user's entry
	Incognito          bool // the request came from an incognito session
}

// UpdateResume saves the current playback position. Called periodically by the player.
// Optionally updates duration if not yet known.
func (s *Store) UpdateResume(ctx context.Context, in ResumeInput) error {
	q := `UPDATE library SET resume_seconds = ?, last_played_at = CURRENT_TIMESTAMP`
	args := []any{in.Position}
	if in.Duration > 0 {
		q += `, duration_seconds = ?`
		args = append(args, in.Duration)
	}
	// Track the actually-watched file so reopening a multi-file torrent resumes
	// the same episode. -1 means the caller didn't know it — leave it untouched.
	if in.FileIndex >= 0 {
		q += `, last_file_index = ?`
		args = append(args, in.FileIndex)
	}
	q += " WHERE id = ?"
	args = append(args, in.ID)
	if !in.IncludeAll {
		q += sqlAndUserID
		args = append(args, in.UserID)
	}
	// A player opened before incognito was switched on still holds the normal
	// entry's ID: its heartbeats must not move that progress.
	if in.Incognito {
		q += " AND incognito = 1"
	}
	// Deliberately tolerant: this endpoint is the player's resume heartbeat.
	// A 0-row UPDATE (entry deleted mid-playback, or an incognito-only session)
	// must stay a silent 200, not an error the player has to handle.
	if _, err := s.db.ExecContext(ctx, q, args...); err != nil {
		return err
	}
	return nil
}

// ProgressInput groups the parameters for UpdateProgressByHash (issue #201).
type ProgressInput struct {
	InfoHash string
	// FileIndex is the file being watched; -1 means "unknown, keep current".
	FileIndex int
	Position  float64
	Duration  float64
	Incognito bool // the request came from an incognito session
}

// watchedRatio is the position/duration fraction at which a title counts as
// watched (issue #201): ≥ 90%.
const watchedRatio = 0.9

// IsWatched reports whether a progress heartbeat marks the title watched.
func IsWatched(position, duration float64) bool {
	return duration > 0 && position/duration >= watchedRatio
}

// UpdateProgressByHash saves a playback heartbeat keyed by (user, infoHash)
// instead of the library row ID — native clients track hashes (issue #201).
// Upsert semantics: a missing row is created (magnet reconstructed from the
// hash, name = hash); an existing row keeps its identity. A zero Duration or
// a negative FileIndex never clobbers the stored values. The watched flag
// mirrors the LATEST heartbeat (position/duration ≥ 90%), so rewatching from
// the start clears it. An incognito heartbeat only ever writes an incognito
// row: over a normal one it is dropped. A normal one over an incognito row leaves
// nothing of it, as if the row had just been created.
func (s *Store) UpdateProgressByHash(ctx context.Context, userID int, in ProgressInput) error {
	hash := strings.TrimSpace(in.InfoHash)
	if hash == "" {
		return errors.New("infoHash is required")
	}
	watched := 0
	if IsWatched(in.Position, in.Duration) {
		watched = 1
	}
	incognitoVal := 0
	if in.Incognito {
		incognitoVal = 1
	}
	fileIndex := in.FileIndex
	if fileIndex < 0 {
		fileIndex = -1
	}
	_, err := s.db.ExecContext(ctx, `
		INSERT INTO library (user_id, info_hash, magnet, name, primary_file_index, total_size,
		                     resume_seconds, duration_seconds, kind, last_file_index, watched, incognito)
		VALUES (?, ?, ?, ?, ?, 0, ?, ?, '', ?, ?, ?)
		ON CONFLICT (user_id, info_hash) DO UPDATE SET
			resume_seconds   = EXCLUDED.resume_seconds,
			duration_seconds = CASE WHEN EXCLUDED.duration_seconds > 0 OR `+leavingIncognito+`
			                    THEN EXCLUDED.duration_seconds ELSE library.duration_seconds END,
			last_file_index  = CASE WHEN EXCLUDED.last_file_index >= 0 OR `+leavingIncognito+`
			                    THEN EXCLUDED.last_file_index ELSE library.last_file_index END,
			watched          = EXCLUDED.watched,
			magnet           = CASE WHEN `+leavingIncognito+` THEN EXCLUDED.magnet ELSE library.magnet END,
			name             = CASE WHEN `+leavingIncognito+` THEN EXCLUDED.name ELSE library.name END,
			primary_file_index = CASE WHEN `+leavingIncognito+`
			                    THEN EXCLUDED.primary_file_index ELSE library.primary_file_index END,
			total_size       = CASE WHEN `+leavingIncognito+` THEN EXCLUDED.total_size ELSE library.total_size END,
			kind             = CASE WHEN `+leavingIncognito+` THEN EXCLUDED.kind ELSE library.kind END,
			added_at         = CASE WHEN `+leavingIncognito+` THEN CURRENT_TIMESTAMP ELSE library.added_at END,
			incognito        = EXCLUDED.incognito,
			last_played_at   = CURRENT_TIMESTAMP
		WHERE `+incognitoMayWrite+`
	`, userID, hash, MagnetPrefix+hash, hash, max(fileIndex, 0), in.Position, in.Duration, fileIndex, watched, incognitoVal)
	return err
}

// Delete removes an entry. Returns an error if the entry isn't owned by user (unless admin).
func (s *Store) Delete(ctx context.Context, id, userID int, includeAll bool) error {
	q := `DELETE FROM library WHERE id = ?`
	args := []any{id}
	if !includeAll {
		q += sqlAndUserID
		args = append(args, userID)
	}
	res, err := s.db.ExecContext(ctx, q, args...)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return ErrNotFound
	}
	return nil
}

// DeleteAll removes every library entry owned by the user. Admins can pass
// includeAll=true to wipe the entire history across users (rarely useful — meant
// mostly for support / DB resets).
func (s *Store) DeleteAll(ctx context.Context, userID int, includeAll bool) (int64, error) {
	q := `DELETE FROM library`
	args := []any{}
	if !includeAll {
		q += " WHERE user_id = ?"
		args = append(args, userID)
	}
	res, err := s.db.ExecContext(ctx, q, args...)
	if err != nil {
		return 0, err
	}
	n, _ := res.RowsAffected()
	return n, nil
}

// scanEntry handles a single row from QueryRow.
func scanEntry(row interface{ Scan(...any) error }) (*Entry, error) {
	var e Entry
	err := row.Scan(
		&e.ID, &e.UserID, &e.InfoHash, &e.Magnet, &e.Name,
		&e.PrimaryFileIndex, &e.LastFileIndex, &e.TotalSize,
		&e.ResumeSeconds, &e.DurationSeconds, &e.Kind, &e.Watched,
		&e.LastPlayedAt, &e.AddedAt,
	)
	if err == sql.ErrNoRows {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return &e, nil
}

// scanEntryRows reuses scanEntry on a rows iterator (separate impl because *sql.Row vs *sql.Rows).
func scanEntryRows(rows *sql.Rows) (*Entry, error) {
	var e Entry
	err := rows.Scan(
		&e.ID, &e.UserID, &e.InfoHash, &e.Magnet, &e.Name,
		&e.PrimaryFileIndex, &e.LastFileIndex, &e.TotalSize,
		&e.ResumeSeconds, &e.DurationSeconds, &e.Kind, &e.Watched,
		&e.LastPlayedAt, &e.AddedAt,
	)
	if err != nil {
		return nil, err
	}
	return &e, nil
}
