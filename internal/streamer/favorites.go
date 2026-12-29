package streamer

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"path/filepath"
	"strings"
	"time"

	"github.com/lgldsilva/jackui/internal/dbutil"
)

// b2i maps a Go bool to the SMALLINT 0/1 the schema uses (pgx won't implicitly
// cast a bool param into a smallint column).
func b2iFav(b bool) int {
	if b {
		return 1
	}
	return 0
}

// FavoritesStore persists "favorite" markings for streamed torrents.
// Favorites are EVICTED LAST by the cache LRU (only when nothing else can
// bring the cache under MaxCacheSize) and preserved by manual clear-all.
//
// Schema: one row per (user_id, torrent name) — each user owns their favorites
// independently; nullable info_hash for cross-reference.
type FavoritesStore struct {
	db *dbutil.DB
}

type Favorite struct {
	Name        string    `json:"name"`     // matches CacheEntry.Path (filesystem name)
	InfoHash    string    `json:"infoHash"` // hex hash, if known
	Magnet      string    `json:"magnet"`   // magnet URI — enables Play from /favorites without re-search
	UserID      int       `json:"userId"`
	FavoritedAt time.Time `json:"favoritedAt"`
	Reason      string    `json:"reason"`   // "manual" | "auto-5min"
	FolderID    *int      `json:"folderId"` // nil = root level; otherwise nested in a FavoriteFolder
	// Sort hints filled by the handler from the metadata cache (a separate DB, so
	// no JOIN here). Zero/nil = unknown (never resolved/probed) — sorts last.
	TotalSize int64 `json:"totalSize,omitempty"` // bytes; 0 = unknown
	Seeders   *int  `json:"seeders,omitempty"`   // nil = never probed
}

// FavoriteFolder represents an organizational folder in the user's favorites tree.
// Subfolders are modeled via ParentID (nil = root level). One user's tree
// can be arbitrarily deep; cycle prevention is handled at Move time.
type FavoriteFolder struct {
	ID        int       `json:"id"`
	UserID    int       `json:"userId"`
	Name      string    `json:"name"`
	ParentID  *int      `json:"parentId"`
	Position  int       `json:"position"`
	Hidden    bool      `json:"hidden"`
	CreatedAt time.Time `json:"createdAt"`
}

// NewFavorites wires the favorites store onto the shared Postgres pool. Schema
// is applied centrally (internal/db migrations).
func NewFavorites(pool *sql.DB) (*FavoritesStore, error) {
	return &FavoritesStore{db: dbutil.Wrap(pool)}, nil
}

// Close is a no-op: the shared pool's lifecycle is owned by main.
func (f *FavoritesStore) Close() {
	// No-op: shared Postgres pool lifecycle is owned by main (S1186).
}

// Add marks a stream as favorite. Idempotent per user — the same user
// re-adding a name refreshes the row; a different user favoriting the same
// name gets their own row (PK is (user_id, name) since migration 0006, so one
// user's Add/Remove can never steal or delete another user's favorite).
// userID=0 means "no auth/legacy". magnet may be empty if unknown.
func (f *FavoritesStore) Add(ctx context.Context, name, infoHash, magnet, reason string, userID int) error {
	_, err := f.AddNamed(ctx, FavoriteAdd{Name: name, InfoHash: infoHash, Magnet: magnet, Reason: reason, UserID: userID})
	return err
}

// ReplaceLinkSource swaps a favorite's http(s) .torrent link for a portable
// magnet, for every favorite of userID with that info_hash. A favorite that
// already holds a magnet is left alone, so a richer source is never replaced.
func (f *FavoritesStore) ReplaceLinkSource(ctx context.Context, userID int, infoHash, magnet string) (int64, error) {
	if f == nil || infoHash == "" || !strings.HasPrefix(magnet, "magnet:") {
		return 0, nil
	}
	res, err := f.db.ExecContext(ctx, `
		UPDATE favorites SET magnet = ?
		WHERE user_id = ? AND info_hash = ?
		  AND (LOWER(magnet) LIKE 'http://%' OR LOWER(magnet) LIKE 'https://%')
	`, magnet, userID, strings.ToLower(infoHash))
	if err != nil {
		return 0, err
	}
	return res.RowsAffected()
}

// Remove unmarks a favorite. If userID > 0 and not includeAll, only that user's row is removed.
func (f *FavoritesStore) Remove(ctx context.Context, name string, userID int, includeAll bool) error {
	if f == nil {
		return nil
	}
	if includeAll {
		_, err := f.db.ExecContext(ctx, "DELETE FROM favorites WHERE name = ?", name)
		return err
	}
	_, err := f.db.ExecContext(ctx, "DELETE FROM favorites WHERE name = ? AND user_id = ?", name, userID)
	return err
}

// RemoveTorrent unmarks userID's favorite of one torrent. The name alone does not
// tell torrents apart, so a favorite of another info_hash, or of none, is kept.
func (f *FavoritesStore) RemoveTorrent(ctx context.Context, name, infoHash string, userID int) error {
	if f == nil || infoHash == "" {
		return nil
	}
	_, err := f.db.ExecContext(ctx,
		"DELETE FROM favorites WHERE name = ? AND user_id = ? AND LOWER(info_hash) = LOWER(?)", name, userID, infoHash)
	return err
}

// NamesOfTorrent lists the user's favorites of one torrent, under any name, and
// the one called name if nothing tells its torrent.
func (f *FavoritesStore) NamesOfTorrent(ctx context.Context, userID int, infoHash, name string) ([]string, error) {
	if f == nil {
		return nil, nil
	}
	rows, err := f.db.QueryContext(ctx, `SELECT name, COALESCE(info_hash, ''), COALESCE(magnet, '') FROM favorites
		WHERE user_id = ? AND (LOWER(info_hash) = ? OR name = ?) ORDER BY name`, userID, strings.ToLower(infoHash), name)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	var out []string
	for rows.Next() {
		var n, hash, magnet string
		if err := rows.Scan(&n, &hash, &magnet); err != nil {
			return nil, err
		}
		if hash = favoriteHash(hash, magnet); hash == "" || strings.EqualFold(hash, infoHash) {
			out = append(out, n)
		}
	}
	return out, rows.Err()
}

// IsFavorite reports whether the given on-disk name is favorited (by any user).
// Used by Streamer cache eviction logic: favorites of all users are deferred to
// the LAST eviction tier (never the first).
func (f *FavoritesStore) IsFavorite(ctx context.Context, name string) bool {
	if f == nil {
		return false
	}
	var n int
	if err := f.db.QueryRowContext(ctx, "SELECT COUNT(*) FROM favorites WHERE name = ?", name).Scan(&n); err != nil {
		// Fail-closed: on a transient DB error (e.g. SQLITE_BUSY) assume favorite,
		// so eviction / ClearAll don't delete protected content on a fluke.
		return true
	}
	return n > 0
}

// IsFavoriteOf reports whether the given name is favorited specifically by a user.
func (f *FavoritesStore) IsFavoriteOf(ctx context.Context, name string, userID int) bool {
	if f == nil {
		return false
	}
	var n int
	if err := f.db.QueryRowContext(ctx, "SELECT COUNT(*) FROM favorites WHERE name = ? AND user_id = ?", name, userID).Scan(&n); err != nil {
		return true // fail-closed (see IsFavorite)
	}
	return n > 0
}

// HashSetForUser returns all info_hashes the user has favorited as a set. Used
// by the search handler to enrich SearchResult with isFavorited via a single
// query instead of IsFavoriteByHash N times. includeAll=true returns hashes
// from all users (admin "all=1"). Empty hashes are skipped.
func (f *FavoritesStore) HashSetForUser(ctx context.Context, userID int, includeAll bool) (map[string]bool, error) {
	if f == nil {
		return map[string]bool{}, nil
	}
	q := `SELECT info_hash FROM favorites WHERE info_hash != ''`
	args := []any{}
	if !includeAll {
		q += ` AND user_id = ?`
		args = append(args, userID)
	}
	rows, err := f.db.QueryContext(ctx, q, args...)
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

// HiddenCurtain is the identity set of favourites living in a hidden folder:
// the info_hashes AND the normalized names the curtain must drop from default
// listings. Names matter because hiding is a per-title decision while linkage
// can be per-hash: a quick-favourite saved without an info_hash (its link
// resolution failed) must still hide its Continue Watching row, and a hash
// stored with unusual casing must still match the library's lowercase hex.
type HiddenCurtain struct {
	Hashes map[string]bool // trimmed lowercase info_hash → hidden
	Names  map[string]bool // trimmed lowercase name → hidden
}

// Empty reports whether the curtain would drop nothing (callers skip the
// per-row work entirely).
func (h HiddenCurtain) Empty() bool {
	return len(h.Hashes) == 0 && len(h.Names) == 0
}

// hiddenFolderIDsSubq renders the IN(...) subquery listing every folder id
// under the curtain: the hidden folders themselves PLUS, recursively, every
// descendant — a subfolder of a hidden folder inherits the veil, otherwise
// moving favourites into a subfolder of a hidden folder would unhide them.
// UNION (not ALL) dedups rows so a corrupted parent chain cannot spin the
// recursion forever (MoveFolder rejects cycles; this is belt-and-braces).
// includeAll=true (admin) spans every user's tree; otherwise the walk is
// scoped to userID.
func hiddenFolderIDsSubq(userID int, includeAll bool) (string, []any) {
	subq := `WITH RECURSIVE hidden_folders(id) AS (
		SELECT id FROM favorite_folders WHERE hidden = 1`
	args := []any{}
	if !includeAll {
		subq += ` AND user_id = ?`
		args = append(args, userID)
	}
	subq += `
		UNION
		SELECT f.id FROM favorite_folders f
		JOIN hidden_folders h ON f.parent_id = h.id`
	if !includeAll {
		subq += ` WHERE f.user_id = ?`
		args = append(args, userID)
	}
	subq += `)
		SELECT id FROM hidden_folders`
	return subq, args
}

// HiddenFavorites returns the identity set (hashes + names) of favourites in a
// hidden folder or its subfolders. Used to keep hidden-folder titles out of
// Continue Watching, the downloads list and search enrichment the same way
// they're kept out of the favourites view. A favourite without an info_hash is
// represented by name alone — it must hide by title, not vanish from the
// curtain.
func (f *FavoritesStore) HiddenFavorites(ctx context.Context, userID int, includeAll bool) (HiddenCurtain, error) {
	if f == nil {
		return HiddenCurtain{}, nil
	}
	subq, args := hiddenFolderIDsSubq(userID, includeAll)
	q := `SELECT COALESCE(name, ''), COALESCE(info_hash, '') FROM favorites
	      WHERE folder_id IN (` + subq + `)`
	rows, err := f.db.QueryContext(ctx, q, args...)
	if err != nil {
		return HiddenCurtain{}, err
	}
	defer rows.Close()
	set := HiddenCurtain{Hashes: map[string]bool{}, Names: map[string]bool{}}
	for rows.Next() {
		var name, hash string
		if rows.Scan(&name, &hash) != nil {
			continue
		}
		if hash = strings.ToLower(strings.TrimSpace(hash)); hash != "" {
			set.Hashes[hash] = true
		}
		if name = strings.ToLower(strings.TrimSpace(name)); name != "" {
			set.Names[name] = true
		}
	}
	return set, rows.Err()
}

// HiddenLocalPath is a (mount, path) the user has marked hidden in the local browser.
type HiddenLocalPath struct {
	Mount string `json:"mount"`
	Path  string `json:"path"`
}

// HiddenLocalPaths returns the local (mount, path) pairs the user has hidden.
func (f *FavoritesStore) HiddenLocalPaths(ctx context.Context, userID int) ([]HiddenLocalPath, error) {
	if f == nil {
		return nil, nil
	}
	rows, err := dbutil.ReaderFrom(ctx, f.db).QueryContext(ctx, `SELECT mount, path FROM hidden_local_paths WHERE user_id = ?`, userID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []HiddenLocalPath
	for rows.Next() {
		var hp HiddenLocalPath
		if err := rows.Scan(&hp.Mount, &hp.Path); err != nil {
			return nil, err
		}
		out = append(out, hp)
	}
	return out, rows.Err()
}

// HiddenLocalPathOwned is a hidden local (mount, path) together with the user
// that hid it. Used by the admin "all users" download view, which must resolve
// each path under the OWNER's scope (UserSubpath mounts) — not the requester's.
type HiddenLocalPathOwned struct {
	UserID int
	Mount  string
	Path   string
}

// HiddenLocalPathsAll returns every hidden local (mount, path) across all users,
// tagged with the owning user_id. Admin-only callers use it so an item one user
// hid stays hidden in the cross-user listing too.
func (f *FavoritesStore) HiddenLocalPathsAll(ctx context.Context) ([]HiddenLocalPathOwned, error) {
	if f == nil {
		return nil, nil
	}
	rows, err := f.db.QueryContext(ctx, `SELECT user_id, mount, path FROM hidden_local_paths`)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	var out []HiddenLocalPathOwned
	for rows.Next() {
		var hp HiddenLocalPathOwned
		if err := rows.Scan(&hp.UserID, &hp.Mount, &hp.Path); err != nil {
			return nil, err
		}
		out = append(out, hp)
	}
	return out, rows.Err()
}

// SetLocalPathHidden hides (hidden=true) or unhides a local (mount, path) for a
// user. Idempotent: hiding an already-hidden path is a no-op.
func (f *FavoritesStore) SetLocalPathHidden(ctx context.Context, userID int, mount, path string, hidden bool) error {
	if f == nil {
		return fmt.Errorf(ErrFavoritesUnavail)
	}
	if hidden {
		_, err := f.db.ExecContext(ctx,
			`INSERT INTO hidden_local_paths(user_id, mount, path) VALUES(?, ?, ?) ON CONFLICT DO NOTHING`,
			userID, mount, path)
		return err
	}
	_, err := f.db.ExecContext(ctx,
		`DELETE FROM hidden_local_paths WHERE user_id = ? AND mount = ? AND path = ?`,
		userID, mount, path)
	return err
}

// IsFavoriteByHash reports whether any favorite row references this infoHash.
func (f *FavoritesStore) IsFavoriteByHash(ctx context.Context, infoHash string) bool {
	if f == nil || infoHash == "" {
		return false
	}
	var n int
	if err := f.db.QueryRowContext(ctx, "SELECT COUNT(*) FROM favorites WHERE info_hash = ?", infoHash).Scan(&n); err != nil {
		return true // fail-closed (see IsFavorite)
	}
	return n > 0
}

// List returns favorites for a user (or all when includeAll=true), most recent first.
func (f *FavoritesStore) List(ctx context.Context, userID int, includeAll, includeHidden bool) ([]Favorite, error) {
	if f == nil {
		return nil, fmt.Errorf(ErrFavoritesUnavail)
	}
	q := `SELECT name, COALESCE(info_hash,''), COALESCE(magnet,''), user_id, favorited_at, reason, folder_id FROM favorites`
	args := []any{}
	conds := []string{}
	if !includeAll {
		conds = append(conds, "user_id = ?")
		args = append(args, userID)
	}
	// Keep favourites that live inside a hidden folder out of the default view —
	// otherwise the "all" listing would leak the items even though the folder is
	// hidden from the sidebar. The recursive subquery makes SUBFOLDERS of a
	// hidden folder inherit the veil. The easter egg opts in via includeHidden.
	if !includeHidden {
		subq, sargs := hiddenFolderIDsSubq(userID, includeAll)
		conds = append(conds, "(folder_id IS NULL OR folder_id NOT IN ("+subq+"))")
		args = append(args, sargs...)
	}
	if len(conds) > 0 {
		q += " WHERE " + strings.Join(conds, " AND ")
	}
	q += " ORDER BY favorited_at DESC"
	rows, err := f.db.QueryContext(ctx, q, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []Favorite{}
	for rows.Next() {
		var fav Favorite
		var folderID sql.NullInt64
		if err := rows.Scan(&fav.Name, &fav.InfoHash, &fav.Magnet, &fav.UserID, &fav.FavoritedAt, &fav.Reason, &folderID); err != nil {
			continue
		}
		if folderID.Valid {
			v := int(folderID.Int64)
			fav.FolderID = &v
		}
		fav.InfoHash = favoriteHash(fav.InfoHash, fav.Magnet) // old rows may have it only in the magnet
		out = append(out, fav)
	}
	return out, rows.Err()
}

// DefaultFavoritesPath returns the standard location inside the stream data dir.
func DefaultFavoritesPath(dataDir string) string {
	return filepath.Join(dataDir, ".favorites.db")
}

// ───── Folders (user-organized favorites tree) ─────

// ListFolders returns all folders for a user. The UI builds the tree
// client-side via parent_id linkage — simpler than recursive SQL.
func (f *FavoritesStore) ListFolders(ctx context.Context, userID int, includeHidden bool) ([]FavoriteFolder, error) {
	if f == nil {
		return nil, nil
	}
	q := `
		SELECT id, user_id, name, parent_id, position, hidden, created_at
		FROM favorite_folders
		WHERE user_id = ?`
	args := []any{userID}
	if !includeHidden {
		// Subfolders of a hidden folder are veiled too (same rule as List).
		subq, sargs := hiddenFolderIDsSubq(userID, false)
		q += ` AND id NOT IN (` + subq + `)`
		args = append(args, sargs...)
	}
	q += ` ORDER BY parent_id, position, name`
	rows, err := f.db.QueryContext(ctx, q, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := make([]FavoriteFolder, 0)
	for rows.Next() {
		var fl FavoriteFolder
		var parent sql.NullInt64
		if err := rows.Scan(&fl.ID, &fl.UserID, &fl.Name, &parent, &fl.Position, &fl.Hidden, &fl.CreatedAt); err != nil {
			return nil, err
		}
		if parent.Valid {
			v := int(parent.Int64)
			fl.ParentID = &v
		}
		out = append(out, fl)
	}
	return out, rows.Err()
}

// CreateFolder makes a new folder under the optional parent. parentID nil
// creates a root-level folder. hidden keeps it out of the default listing.
func (f *FavoritesStore) CreateFolder(ctx context.Context, userID int, name string, parentID *int, hidden bool) (*FavoriteFolder, error) {
	if f == nil {
		return nil, fmt.Errorf("favorites store nil")
	}
	if err := f.CheckFolder(ctx, userID, parentID); err != nil {
		return nil, err
	}
	var parent interface{}
	if parentID != nil {
		parent = *parentID
	}
	var id int64
	err := f.db.QueryRowContext(ctx, `
		INSERT INTO favorite_folders (user_id, name, parent_id, position, hidden)
		VALUES (?, ?, ?, COALESCE((SELECT MAX(position)+1 FROM favorite_folders WHERE user_id = ? AND parent_id IS NOT DISTINCT FROM ?), 0), ?) RETURNING id
	`, userID, name, parent, userID, parent, b2iFav(hidden)).Scan(&id)
	if err != nil {
		return nil, err
	}
	return f.GetFolder(ctx, userID, int(id))
}

// SetFolderHidden flips a folder's hidden curtain.
func (f *FavoritesStore) SetFolderHidden(ctx context.Context, userID, id int, hidden bool) error {
	if f == nil {
		return nil
	}
	_, err := f.db.ExecContext(ctx, `UPDATE favorite_folders SET hidden = ? WHERE id = ? AND user_id = ?`, b2iFav(hidden), id, userID)
	return err
}

// GetFolder fetches a single folder; returns error if it doesn't belong to user.
func (f *FavoritesStore) GetFolder(ctx context.Context, userID, id int) (*FavoriteFolder, error) {
	row := f.db.QueryRowContext(ctx, `
		SELECT id, user_id, name, parent_id, position, hidden, created_at
		FROM favorite_folders WHERE id = ? AND user_id = ?
	`, id, userID)
	var fl FavoriteFolder
	var parent sql.NullInt64
	if err := row.Scan(&fl.ID, &fl.UserID, &fl.Name, &parent, &fl.Position, &fl.Hidden, &fl.CreatedAt); err != nil {
		return nil, err
	}
	if parent.Valid {
		v := int(parent.Int64)
		fl.ParentID = &v
	}
	return &fl, nil
}

// RenameFolder updates the display name.
func (f *FavoritesStore) RenameFolder(ctx context.Context, userID, id int, newName string) error {
	if f == nil {
		return nil
	}
	_, err := f.db.ExecContext(ctx, `UPDATE favorite_folders SET name = ? WHERE id = ? AND user_id = ?`, newName, id, userID)
	return err
}

// MoveFolder re-parents a folder. Pass nil to move to root. Cycle prevention:
// walk the parent chain — if we encounter the folder being moved, reject.
func (f *FavoritesStore) MoveFolder(ctx context.Context, userID, id int, newParent *int) error {
	if f == nil {
		return nil
	}
	if newParent != nil {
		if err := f.CheckFolder(ctx, userID, newParent); err != nil {
			return err
		}
		if err := f.rejectFolderCycle(ctx, userID, id, *newParent); err != nil {
			return err
		}
	}
	var parent interface{}
	if newParent != nil {
		parent = *newParent
	}
	_, err := f.db.ExecContext(ctx, `UPDATE favorite_folders SET parent_id = ? WHERE id = ? AND user_id = ?`, parent, id, userID)
	return err
}

// rejectFolderCycle walks up the chain from newParent and fails if it ever meets
// `id`. Tree depth in practice is small (~5); a linear walk is fine. Only
// ErrNoRows ends the walk early: a failed/cancelled read must not be taken for
// "chain ended", which would skip the check and still write the move.
func (f *FavoritesStore) rejectFolderCycle(ctx context.Context, userID, id, newParent int) error {
	cur := newParent
	for hops := 0; hops < 64; hops++ {
		if cur == id {
			return fmt.Errorf("cannot move folder into one of its descendants")
		}
		var p sql.NullInt64
		row := f.db.QueryRowContext(ctx, `SELECT parent_id FROM favorite_folders WHERE id = ? AND user_id = ?`, cur, userID)
		if err := row.Scan(&p); err != nil {
			if errors.Is(err, sql.ErrNoRows) {
				return nil
			}
			return err
		}
		if !p.Valid {
			return nil
		}
		cur = int(p.Int64)
	}
	return nil
}

// DeleteFolder removes a folder. ON DELETE CASCADE removes subfolders too;
// favorites in deleted folders fall back to root (ON DELETE SET NULL).
func (f *FavoritesStore) DeleteFolder(ctx context.Context, userID, id int) error {
	if f == nil {
		return nil
	}
	_, err := f.db.ExecContext(ctx, `DELETE FROM favorite_folders WHERE id = ? AND user_id = ?`, id, userID)
	return err
}

// MoveFavoriteToFolder reassigns a favorite to a folder (nil = root), whether or
// not it is behind the curtain. User requests go through MoveFavorite.
func (f *FavoritesStore) MoveFavoriteToFolder(ctx context.Context, userID int, name string, folderID *int) error {
	_, err := f.MoveFavorite(ctx, userID, name, folderID, true)
	return err
}
