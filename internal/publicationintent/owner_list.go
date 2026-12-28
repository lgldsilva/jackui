package publicationintent

import "context"

// MaxOwnerList bounds one ForOwner listing. A Drive request has no file cap:
// the files of a pack are listed as one summary each (Packs, page by page
// with PackPage) and the Downloads page asks ForOwnerStandalone for the rest.
const MaxOwnerList = 500

// ForOwner lists an owner's intents, newest first, for display. When the owner
// has more than limit intents, the unfinished ones (staged, publishing,
// remote_created) are picked before any finished one, so a long backlog of
// completed or failed publications never hides an upload still in flight (a
// verified one with a seed change pending is not prioritised: it is no longer
// uploading and stays reachable on Drive); the page is still returned newest
// first. Origin is not hydrated (Get does); nothing here is evidence or a
// claim. The intents named in without are skipped.
func (s *Store) ForOwner(ctx context.Context, owner int64, limit int, without ...string) ([]Intent, error) {
	if !s.valid() || ctx == nil || limit <= 0 || limit > MaxOwnerList {
		return nil, ErrInvalid
	}
	rows, err := s.db.QueryContext(ctx, qIntentsByOwner, owner, limit, idList(without))
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []Intent{}
	for rows.Next() {
		in, err := scanArchivedIntent(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, in)
	}
	return out, rows.Err()
}
