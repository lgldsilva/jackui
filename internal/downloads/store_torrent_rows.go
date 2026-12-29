package downloads

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"fmt"
	"slices"
	"strings"
)

// queryer is what a listing needs of *dbutil.DB or *dbutil.Tx.
type queryer interface {
	QueryContext(ctx context.Context, query string, args ...any) (*sql.Rows, error)
}

const (
	sqlTorrentsOf = `SELECT DISTINCT lower(info_hash) FROM downloads WHERE user_id = ? AND id = ANY(?) AND info_hash <> ''`
	sqlTorrents   = `WHERE user_id = ? AND (id = ANY(?) OR info_hash = ANY(?)) ORDER BY id`
	sqlDeleteRows = `DELETE FROM downloads WHERE user_id = ? AND id = ANY(?) RETURNING ` + dlColumns
)

// TorrentRows returns every row userID has of the torrents of the rows ids,
// whatever its status. Archived rows join only when a row asked for is archived
// too: from the other lists nobody sees them. A row that seeds a Drive publication
// belongs to that publication, so it joins only when it was asked for. Ids that are
// not userID's are left out. archivedLeft counts the archived rows of those torrents
// that did not join.
func (s *Store) TorrentRows(ctx context.Context, userID int, ids []int) (rows []Download, archivedLeft int, err error) {
	return torrentRows(ctx, s.db, userID, ids, "")
}

func idsOf(rows []Download) (ids []int) {
	for _, d := range rows {
		ids = append(ids, d.ID)
	}
	return ids
}

func torrentRows(ctx context.Context, x queryer, userID int, ids []int, lock string) (rows []Download, archivedLeft int, err error) {
	if len(ids) == 0 {
		return nil, 0, nil
	}
	hashes, err := hashesOf(ctx, x, userID, ids)
	if err != nil {
		return nil, 0, err
	}
	all, err := listStrict(ctx, x, sqlTorrents+lock, userID, ids, hashes)
	if err != nil {
		return nil, 0, err
	}
	asked, fromArchive := func(d Download) bool { return slices.Contains(ids, d.ID) }, map[string]bool{}
	for _, d := range all {
		if asked(d) && d.Archived() {
			fromArchive[d.InfoHash] = true
		}
	}
	rows = slices.DeleteFunc(all, func(d Download) bool {
		out := !asked(d) && (d.KeepSeeding || (d.Archived() && !fromArchive[d.InfoHash]))
		if out && d.Archived() {
			archivedLeft++
		}
		return out
	})
	return rows, archivedLeft, nil
}

// hashesOf returns the torrents of the rows, in both spellings.
func hashesOf(ctx context.Context, x queryer, userID int, ids []int) ([]string, error) {
	rows, err := x.QueryContext(ctx, sqlTorrentsOf, userID, ids)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	out := []string{}
	for rows.Next() {
		var hash string
		if err := rows.Scan(&hash); err != nil {
			return nil, err
		}
		out = append(out, hash, strings.ToUpper(hash))
	}
	return out, rows.Err()
}

// SelectionOf identifies a set of rows, so that what a user confirmed can be told
// from what would be removed now.
func SelectionOf(rows []Download) string {
	ids := idsOf(rows)
	slices.Sort(ids)
	sum := sha256.Sum256([]byte(fmt.Sprint(ids)))
	return hex.EncodeToString(sum[:16])
}

// RemoveTorrents deletes the rows TorrentRows names and returns them as they were
// when they went, with every other row left, of any user. All in one transaction
// that nothing can join halfway: an error, agreed's included (it sees the rows
// before they go), leaves every row in place.
func (s *Store) RemoveTorrents(ctx context.Context, userID int, ids []int, agreed func([]Download) error) (removed, remaining []Download, err error) {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return nil, nil, err
	}
	defer func() { _ = tx.Rollback() }()
	if err := lockQueue(ctx, tx, userID); err != nil {
		return nil, nil, err
	}
	chosen, _, err := torrentRows(ctx, tx, userID, ids, " FOR UPDATE")
	if err == nil {
		err = agreed(chosen)
	}
	if err != nil {
		return nil, nil, err
	}
	if removed, err = queryStrict(ctx, tx, sqlDeleteRows, userID, append([]int{}, idsOf(chosen)...)); err != nil {
		return nil, nil, err
	}
	if remaining, err = listStrict(ctx, tx, "ORDER BY id"); err != nil {
		return nil, nil, err
	}
	hashes := map[string]bool{}
	for _, d := range removed {
		if hashes[d.InfoHash] {
			continue
		}
		hashes[d.InfoHash] = true
		if err := dropUnusedPrefs(ctx, tx, userID, d.InfoHash); err != nil {
			return nil, nil, err
		}
	}
	if err := recordGoals(ctx, tx, removed, true); err != nil {
		return nil, nil, err
	}
	if err := tx.Commit(); err != nil {
		return nil, nil, err
	}
	for hash := range hashes {
		s.limitsChanged(hash)
	}
	slices.SortFunc(removed, func(a, b Download) int { return a.ID - b.ID })
	return removed, remaining, nil
}
