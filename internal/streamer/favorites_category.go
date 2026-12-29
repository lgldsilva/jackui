package streamer

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"log/slog"
	"regexp"
	"strings"
	"unicode"

	"github.com/anacrolix/torrent/metainfo"
	"github.com/lgldsilva/jackui/internal/dbutil"
)

// ErrFavoriteFolderNotFound is returned when a target folder does not exist or
// belongs to another user (the two are deliberately indistinguishable).
var ErrFavoriteFolderNotFound = errors.New("favorite folder not found")

// maxCategoryFolderRunes bounds an auto-created folder name.
const maxCategoryFolderRunes = 100

// favoriteFilingLockSQL serializes the filing of one user's new favorites, so
// two concurrent adds can't create "Movies" and "movies".
const favoriteFilingLockSQL = `SELECT pg_advisory_xact_lock(hashtextextended('favorites.filing', ?))`

// FolderChoice is a folder the user picked explicitly; a nil ID is the root.
type FolderChoice struct {
	ID *int `json:"id"`
}

// FavoriteAdd describes a favorite to save and what is known about where it goes.
type FavoriteAdd struct {
	Name, InfoHash, Magnet, Reason string
	UserID                         int
	Category                       string        // the torrent's category as the indexer names it
	Folder                         *FolderChoice // explicit pick; nil = file by category
	Reveal                         bool          // the hidden curtain is open
}

// filingFolder is the slice of a folder that filing decisions need.
type filingFolder struct {
	id        int
	name      string
	topLevel  bool
	concealed bool // hidden itself or under a hidden folder
}

// FavoriteSaved is how AddFiled stored a favorite.
type FavoriteSaved struct {
	Name       string // not always the one asked for: see freeName
	FolderKept bool   // an explicit Folder was not applied
}

// AddFiled saves a favorite and picks its folder. A favorite that already
// exists keeps its folder.
//
// Only failures of the automatic category lookup fall back to the root: a
// failure to read the folders fails the call, since filing blindly could expose
// a title that belongs behind the curtain.
func (f *FavoritesStore) AddFiled(ctx context.Context, a FavoriteAdd) (saved FavoriteSaved, err error) {
	if f == nil {
		return saved, nil
	}
	tx, err := f.db.BeginTx(ctx, nil)
	if err != nil {
		return saved, err
	}
	defer func() { _ = tx.Rollback() }()
	if _, err := tx.ExecContext(ctx, favoriteFilingLockSQL, a.UserID); err != nil {
		return saved, err
	}
	if a.Name, err = freeName(ctx, tx, a); err != nil {
		return saved, err
	}
	folder, err := fileFavorite(ctx, tx, a)
	if err != nil {
		return saved, err
	}
	if err := upsertFavorite(ctx, tx, a, folder); err != nil {
		return saved, err
	}
	if err := tx.Commit(); err != nil {
		return saved, err
	}
	return FavoriteSaved{Name: a.Name, FolderKept: a.Folder != nil && !sameFolder(folder, a.Folder.ID)}, nil
}

// freeName is the name to save a under. A user has one favorite per name, so
// one of ANOTHER torrent already called that would be overwritten and lost: the
// new one is told apart by its hash, and found again under that name even when
// the plain one is free by then.
func freeName(ctx context.Context, tx *dbutil.Tx, a FavoriteAdd) (string, error) {
	hash := favoriteHash(a.InfoHash, a.Magnet)
	names := []string{a.Name}
	if hash != "" {
		names = append(names, a.Name+" ["+hash[:min(8, len(hash))]+"]", a.Name+" ["+hash+"]")
	}
	free := ""
	for try := 0; ; try++ {
		name := fmt.Sprintf("%s (%d)", names[len(names)-1], try-len(names)+2)
		if try < len(names) {
			name = names[try]
		}
		row, err := nameOwner(ctx, tx, a, hash, name)
		switch {
		case err != nil:
			return "", err
		case row == nameOurs || row == nameUntold && free == "" && try == 0:
			return name, nil
		case row == nameFree && free == "":
			free = name
		}
		if free != "" && try >= len(names)-1 {
			return free, nil
		}
	}
}

// tellingSuffix is what freeName adds to a name.
var tellingSuffix = regexp.MustCompile(`^(.+) \[([0-9a-f]{8,})\](?: \(\d+\))?$`)

// plainName is the name before freeName told it apart, "" when it did not: on
// disk the torrent goes by that one.
func plainName(name, hash string) string {
	m := tellingSuffix.FindStringSubmatch(name)
	if m == nil || !strings.HasPrefix(hash, m[2]) {
		return ""
	}
	return m[1]
}

type owner int

const (
	nameFree owner = iota
	nameOurs
	nameUntold // the row, or the new favorite, has nothing that tells its torrent
	nameTaken
)

// nameOwner tells whose the favorite called name is.
func nameOwner(ctx context.Context, tx *dbutil.Tx, a FavoriteAdd, hash, name string) (owner, error) {
	var other, magnet string
	err := tx.QueryRowContext(ctx, `SELECT COALESCE(info_hash, ''), COALESCE(magnet, '') FROM favorites WHERE user_id = ? AND name = ?`, a.UserID, name).Scan(&other, &magnet)
	if errors.Is(err, sql.ErrNoRows) {
		return nameFree, nil
	}
	if err != nil {
		return nameFree, err
	}
	other = favoriteHash(other, magnet)
	switch {
	case hash != "" && other != "":
		if hash == other {
			return nameOurs, nil
		}
		return nameTaken, nil // even with the same link: what it serves may change
	case a.Magnet != "" && a.Magnet == magnet:
		return nameOurs, nil
	case other == "", hash == "" && a.Magnet == "":
		return nameUntold, nil
	}
	return nameTaken, nil // also by a link nobody could resolve: it must not replace a known torrent's
}

// favoriteHash is the torrent of a favorite, "" when nothing tells: old rows
// may have it only in the magnet.
func favoriteHash(infoHash, magnet string) string {
	if infoHash != "" {
		return strings.ToLower(infoHash)
	}
	if m, err := metainfo.ParseMagnetUri(magnet); err == nil && !m.InfoHash.IsZero() {
		return m.InfoHash.HexString()
	}
	return ""
}

// AddNamed is Add, and returns the name it was stored under: see freeName.
func (f *FavoritesStore) AddNamed(ctx context.Context, a FavoriteAdd) (string, error) {
	if f == nil {
		return a.Name, nil
	}
	tx, err := f.db.BeginTx(ctx, nil)
	if err != nil {
		return "", err
	}
	defer func() { _ = tx.Rollback() }()
	if _, err := tx.ExecContext(ctx, favoriteFilingLockSQL, a.UserID); err != nil {
		return "", err
	}
	if a.Name, err = freeName(ctx, tx, a); err != nil {
		return "", err
	}
	if err := upsertFavorite(ctx, tx, a, nil); err != nil {
		return "", err
	}
	return a.Name, tx.Commit()
}

// upsertFavorite: folder is of a new row only; re-adding never moves one.
func upsertFavorite(ctx context.Context, tx *dbutil.Tx, a FavoriteAdd, folder *int) error {
	_, err := tx.ExecContext(ctx, `
		INSERT INTO favorites(name, info_hash, magnet, reason, user_id, folder_id) VALUES(?, ?, ?, ?, ?, ?)
		ON CONFLICT (user_id, name) DO UPDATE SET
			info_hash    = CASE WHEN excluded.info_hash != '' THEN excluded.info_hash ELSE favorites.info_hash END,
			magnet       = CASE WHEN excluded.magnet != '' THEN excluded.magnet ELSE favorites.magnet END,
			reason       = excluded.reason,
			favorited_at = CURRENT_TIMESTAMP
	`, a.Name, a.InfoHash, a.Magnet, a.Reason, a.UserID, folder)
	return err
}

// fileFavorite returns the folder the favorite is (or will be) in.
func fileFavorite(ctx context.Context, tx *dbutil.Tx, a FavoriteAdd) (*int, error) {
	folders, err := loadFilingFolders(ctx, tx, a.UserID)
	if err != nil {
		return nil, err
	}
	if a.Folder != nil && a.Folder.ID != nil && !hasFolder(folders, *a.Folder.ID) {
		return nil, ErrFavoriteFolderNotFound
	}
	current, exists, err := currentFolder(ctx, tx, a.UserID, a.Name)
	if err != nil || exists {
		return current, err
	}
	siblings, err := siblingFolders(ctx, tx, a)
	if err != nil {
		return nil, err
	}
	veiled := firstConcealed(siblings, folders)
	switch {
	case veiled != nil && !a.Reveal:
		return veiled, nil
	case a.Folder != nil:
		return a.Folder.ID, nil
	case veiled != nil:
		return veiled, nil
	case len(siblings) > 0:
		return siblings[0], nil
	}
	return fileByCategory(ctx, tx, a, folders)
}

func loadFilingFolders(ctx context.Context, tx *dbutil.Tx, userID int) ([]filingFolder, error) {
	subq, sargs := hiddenFolderIDsSubq(userID, false)
	rows, err := tx.QueryContext(ctx, `
		SELECT id, name, parent_id IS NULL, id IN (`+subq+`)
		FROM favorite_folders WHERE user_id = ? ORDER BY position, id`, append(sargs, userID)...)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	var out []filingFolder
	for rows.Next() {
		var fl filingFolder
		if err := rows.Scan(&fl.id, &fl.name, &fl.topLevel, &fl.concealed); err != nil {
			return nil, err
		}
		out = append(out, fl)
	}
	return out, rows.Err()
}

func currentFolder(ctx context.Context, tx *dbutil.Tx, userID int, name string) (folder *int, exists bool, err error) {
	var id sql.NullInt64
	err = tx.QueryRowContext(ctx, `SELECT folder_id FROM favorites WHERE user_id = ? AND name = ?`, userID, name).Scan(&id)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, false, nil
	}
	return nullIntPtr(id), err == nil, err
}

// siblingFolders lists the folders (nil = root) of the user's other favorites of
// the same torrent, newest first: the search card and the player may save one
// torrent under different names.
func siblingFolders(ctx context.Context, tx *dbutil.Tx, a FavoriteAdd) ([]*int, error) {
	if a.InfoHash == "" {
		return nil, nil
	}
	rows, err := tx.QueryContext(ctx, `
		SELECT folder_id FROM favorites
		WHERE user_id = ? AND LOWER(info_hash) = ? ORDER BY favorited_at DESC, name`,
		a.UserID, strings.ToLower(a.InfoHash))
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	var out []*int
	for rows.Next() {
		var id sql.NullInt64
		if err := rows.Scan(&id); err != nil {
			return nil, err
		}
		out = append(out, nullIntPtr(id))
	}
	return out, rows.Err()
}

// fileByCategory resolves the top-level folder of the torrent's category,
// creating it when missing. It returns the root when there is no category or
// when the category lookup or the creation fails.
func fileByCategory(ctx context.Context, tx *dbutil.Tx, a FavoriteAdd, folders []filingFolder) (*int, error) {
	name := CategoryFolderName(a.Category)
	if name == "" {
		err := inSavepoint(ctx, tx, func() (err error) {
			name, err = knownCategory(ctx, tx, a.UserID, a.InfoHash)
			return err
		})
		if err != nil {
			return nil, err
		}
	}
	if name == "" {
		return nil, nil
	}
	if id := matchCategoryFolder(folders, name); id != nil {
		return id, nil
	}
	var created *int
	err := inSavepoint(ctx, tx, func() (err error) {
		created, err = createCategoryFolder(ctx, tx, a.UserID, name)
		return err
	})
	return created, err
}

// inSavepoint runs fn so that its failure is logged and undone without aborting
// the surrounding transaction. It only returns an error when the savepoint
// itself fails (e.g. the connection or the context is gone).
func inSavepoint(ctx context.Context, tx *dbutil.Tx, fn func() error) error {
	if _, err := tx.ExecContext(ctx, `SAVEPOINT favorite_filing`); err != nil {
		return err
	}
	if ferr := fn(); ferr != nil {
		slog.WarnContext(ctx, "favorites: category folder unavailable, filing at the root", "err", ferr)
		_, err := tx.ExecContext(ctx, `ROLLBACK TO SAVEPOINT favorite_filing`)
		return err
	}
	_, err := tx.ExecContext(ctx, `RELEASE SAVEPOINT favorite_filing`)
	return err
}

// knownCategory looks the torrent up in the user's own downloads, then in their
// search history. *arr downloads are skipped (their category is the *arr's own
// label, such as "radarr") and so are incognito searches.
func knownCategory(ctx context.Context, tx *dbutil.Tx, userID int, infoHash string) (string, error) {
	if infoHash == "" {
		return "", nil
	}
	for _, q := range []string{
		`SELECT category FROM downloads WHERE user_id = ? AND info_hash IN (?, ?) AND source != 'arr' AND category != '' GROUP BY category ORDER BY MAX(id) DESC`,
		`SELECT category FROM results WHERE user_id = ? AND info_hash IN (?, ?) AND incognito = 0 AND category != '' GROUP BY category ORDER BY MAX(id) DESC`,
	} {
		name, err := firstUsefulCategory(ctx, tx, q, userID, strings.ToLower(infoHash), strings.ToUpper(infoHash))
		if err != nil || name != "" {
			return name, err
		}
	}
	return "", nil
}

func firstUsefulCategory(ctx context.Context, tx *dbutil.Tx, q string, args ...any) (string, error) {
	rows, err := tx.QueryContext(ctx, q, args...)
	if err != nil {
		return "", err
	}
	defer func() { _ = rows.Close() }()
	for rows.Next() {
		var category string
		if err := rows.Scan(&category); err != nil {
			return "", err
		}
		if name := CategoryFolderName(category); name != "" {
			return name, nil
		}
	}
	return "", rows.Err()
}

// createCategoryFolder inserts a visible top-level folder. The folder CRUD does
// not take the filing lock, so a concurrent creation of the same name is re-read.
func createCategoryFolder(ctx context.Context, tx *dbutil.Tx, userID int, name string) (*int, error) {
	if _, err := tx.ExecContext(ctx, `
		INSERT INTO favorite_folders (user_id, name, parent_id, position, hidden)
		VALUES (?, ?, NULL, COALESCE((SELECT MAX(position)+1 FROM favorite_folders WHERE user_id = ? AND parent_id IS NULL), 0), 0)
		ON CONFLICT DO NOTHING`, userID, name, userID); err != nil {
		return nil, err
	}
	var id int
	err := tx.QueryRowContext(ctx, `SELECT id FROM favorite_folders WHERE user_id = ? AND parent_id IS NULL AND name = ?`, userID, name).Scan(&id)
	if err != nil {
		return nil, err
	}
	return &id, nil
}

// CategoryFolderName turns a category label ("Movies/HD") into the name of its
// top-level favorites folder ("Movies"), or "" when it names nothing useful to
// group by: empty, "all", "other" or a bare numeric torznab ID.
func CategoryFolderName(category string) string {
	if i := strings.IndexAny(category, `/\`); i >= 0 {
		category = category[:i]
	}
	name := strings.TrimSpace(strings.Map(func(r rune) rune {
		if unicode.IsControl(r) || r == unicode.ReplacementChar {
			return -1
		}
		return r
	}, category))
	if runes := []rune(name); len(runes) > maxCategoryFolderRunes {
		name = strings.TrimSpace(string(runes[:maxCategoryFolderRunes]))
	}
	if strings.EqualFold(name, "all") || strings.EqualFold(name, "other") || strings.Trim(name, "0123456789") == "" {
		return ""
	}
	return name
}

// categoryKey folds the two category vocabularies in use — the indexer's torznab
// labels and JackUI's own (handlers/classify.go) — so a title corrected to
// "Adult" still lands in the user's (possibly hidden) "XXX" folder.
func categoryKey(name string) string {
	key := strings.ToLower(strings.TrimSpace(name))
	switch key {
	case "xxx":
		return "adult"
	case "audio":
		return "music"
	case "console":
		return "games"
	}
	return key
}

// matchCategoryFolder picks the top-level folder for a category: a hidden
// equivalent wins (never expose what the user veiled), then the same name, then
// any equivalent.
func matchCategoryFolder(folders []filingFolder, name string) *int {
	var same, equivalent *int
	for i := range folders {
		fl := &folders[i]
		if !fl.topLevel || categoryKey(fl.name) != categoryKey(name) {
			continue
		}
		if fl.concealed {
			return &fl.id
		}
		if same == nil && strings.EqualFold(strings.TrimSpace(fl.name), name) {
			same = &fl.id
		}
		if equivalent == nil {
			equivalent = &fl.id
		}
	}
	if same != nil {
		return same
	}
	return equivalent
}

func firstConcealed(ids []*int, folders []filingFolder) *int {
	for _, id := range ids {
		for _, fl := range folders {
			if id != nil && fl.id == *id && fl.concealed {
				return id
			}
		}
	}
	return nil
}

func hasFolder(folders []filingFolder, id int) bool {
	for _, fl := range folders {
		if fl.id == id {
			return true
		}
	}
	return false
}

func sameFolder(a, b *int) bool {
	if a == nil || b == nil {
		return a == b
	}
	return *a == *b
}

func nullIntPtr(n sql.NullInt64) *int {
	if !n.Valid {
		return nil
	}
	v := int(n.Int64)
	return &v
}

// CheckFolder returns ErrFavoriteFolderNotFound unless id is one of the user's
// folders. nil (the root) is always valid.
func (f *FavoritesStore) CheckFolder(ctx context.Context, userID int, id *int) error {
	if f == nil || id == nil {
		return nil
	}
	_, err := f.GetFolder(ctx, userID, *id)
	if errors.Is(err, sql.ErrNoRows) {
		return ErrFavoriteFolderNotFound
	}
	return err
}

// ErrFavoriteChanged: the name now belongs to a favorite of another torrent.
var ErrFavoriteChanged = errors.New("the favorite is of another torrent now")

// FavoriteRef names a favorite. A name may pass to another torrent between the
// listing and the write: InfoHash, when known, is the torrent it was of.
type FavoriteRef struct{ Name, InfoHash string }

// writeAs runs write on the favorites called fav.Name, locked, whose torrent is
// still fav's (or untold), giving it their owners. Without any it does nothing.
func (f *FavoritesStore) writeAs(ctx context.Context, fav FavoriteRef, userID int, everyone bool, write func(tx *dbutil.Tx, owners []int) error) error {
	tx, err := f.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()
	owners, others, err := lockFavorites(ctx, tx, fav, userID, everyone)
	switch {
	case err != nil:
		return err
	case len(owners) == 0 && others:
		return ErrFavoriteChanged
	case len(owners) == 0:
		return nil
	}
	if err := write(tx, owners); err != nil {
		return err
	}
	return tx.Commit()
}

// lockFavorites: others tells that some of that name is of another torrent.
func lockFavorites(ctx context.Context, tx *dbutil.Tx, fav FavoriteRef, userID int, everyone bool) (owners []int, others bool, err error) {
	rows, err := tx.QueryContext(ctx, `SELECT user_id, COALESCE(info_hash, ''), COALESCE(magnet, '') FROM favorites
		WHERE name = ? AND (user_id = ? OR ?) ORDER BY user_id FOR UPDATE`, fav.Name, userID, everyone)
	if err != nil {
		return nil, false, err
	}
	defer func() { _ = rows.Close() }()
	for rows.Next() {
		var owner int
		var hash, magnet string
		if err := rows.Scan(&owner, &hash, &magnet); err != nil {
			return nil, false, err
		}
		hash = favoriteHash(hash, magnet)
		if fav.InfoHash != "" && hash != "" && !strings.EqualFold(hash, fav.InfoHash) {
			others = true
			continue
		}
		owners = append(owners, owner)
	}
	return owners, others, rows.Err()
}

// MoveFavorite reassigns a favorite to a folder (nil = root). While the curtain
// is closed a favorite behind it stays put and kept is true.
func (f *FavoritesStore) MoveFavorite(ctx context.Context, userID int, fav FavoriteRef, folder *int, reveal bool) (kept bool, err error) {
	if f == nil {
		return false, nil
	}
	if err := f.CheckFolder(ctx, userID, folder); err != nil {
		return false, err
	}
	err = f.writeAs(ctx, fav, userID, false, func(tx *dbutil.Tx, owners []int) error {
		veil, vargs := curtainCond(userID, false, reveal)
		res, err := tx.ExecContext(ctx, `UPDATE favorites SET folder_id = ? WHERE name = ? AND user_id = ANY(?)`+veil,
			append([]any{folder, fav.Name, owners}, vargs...)...)
		if err != nil {
			return err
		}
		n, err := res.RowsAffected()
		kept = n == 0 && !reveal
		return err
	})
	return kept && err == nil, err
}

// RemoveFavorite is Remove for a user's request: while the curtain is closed it
// leaves favorites behind it alone, silently.
func (f *FavoritesStore) RemoveFavorite(ctx context.Context, fav FavoriteRef, userID int, includeAll, reveal bool) error {
	if f == nil {
		return nil
	}
	return f.writeAs(ctx, fav, userID, includeAll, func(tx *dbutil.Tx, owners []int) error {
		veil, vargs := curtainCond(userID, includeAll, reveal)
		_, err := tx.ExecContext(ctx, `DELETE FROM favorites WHERE name = ? AND user_id = ANY(?)`+veil, append([]any{fav.Name, owners}, vargs...)...)
		return err
	})
}

// curtainCond is the AND condition that leaves out favorites behind the curtain.
func curtainCond(userID int, includeAll, reveal bool) (string, []any) {
	if reveal {
		return "", nil
	}
	subq, args := hiddenFolderIDsSubq(userID, includeAll)
	return ` AND (folder_id IS NULL OR folder_id NOT IN (` + subq + `))`, args
}
