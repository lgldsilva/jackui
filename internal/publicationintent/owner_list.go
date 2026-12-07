package publicationintent

import "context"

// MaxOwnerList bounds one ForOwner listing.
const MaxOwnerList = 200

// ForOwner lists an owner's intents, newest first, for display. Origin is
// not hydrated (Get does); nothing here is evidence or a claim.
func (s *Store) ForOwner(ctx context.Context, owner int64, limit int) ([]Intent, error) {
	if !s.valid() || ctx == nil || limit <= 0 || limit > MaxOwnerList {
		return nil, ErrInvalid
	}
	rows, err := s.db.QueryContext(ctx, `SELECT `+intentColumns+` FROM publication_intents
	 WHERE owner_id = $1 ORDER BY created_at DESC, id DESC LIMIT $2`, owner, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []Intent{}
	for rows.Next() {
		in, err := scanIntent(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, in)
	}
	return out, rows.Err()
}
