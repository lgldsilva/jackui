package downloads

import "context"

// OwnerRowsAfter pages ONE owner's rows in bounded keyset reads: the rows
// with id > afterID in ascending id order, at most limit (<=0 is refused, a
// limit above ListMaxResults is clamped to it). Unlike List — capped at
// ListMaxResults and newest-first for the UI poll — it walks the whole table
// for owners with more rows than the list cap (the file manager listing),
// one bounded page at a time; the caller advances afterID with the last row's
// id and stops on a short page.
func (s *Store) OwnerRowsAfter(ctx context.Context, userID int, afterID int64, limit int) ([]Download, error) {
	if limit < 1 {
		return nil, nil
	}
	if limit > ListMaxResults {
		limit = ListMaxResults
	}
	rows, err := s.db.QueryContext(ctx, dlSelect+"WHERE user_id=? AND id>? ORDER BY id LIMIT ?", userID, afterID, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	return scanSlice(rows)
}
