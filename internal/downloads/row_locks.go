package downloads

import (
	"context"
	"strings"

	"github.com/lgldsilva/jackui/internal/dbutil"
)

// Two writers of the same rows deadlock when each holds one the other waits
// for. So every transaction or statement that writes several rows of
// `downloads` takes them in ascending id: a statement through a sub-select
// ending in ORDER BY id FOR UPDATE, a loop by sorting its ids.

// lockQueue serializes, until the transaction ends, everything that adds or
// deletes rows of one user: whether a row is the first or the last of its
// torrent, and which places the queue has to give, is only right while nobody
// else changes them. Always taken before any row.
func lockQueue(ctx context.Context, x execer, userID int) error {
	_, err := x.ExecContext(ctx, `SELECT pg_advisory_xact_lock(hashtextextended('downloads.queue', ?))`, userID)
	return err
}

// lockedRows are the rows an add works on, by id.
type lockedRows struct {
	torrent []*Download // the owner's rows of the torrent
	waiting []*Download // for QueueTop: the rows of their other waiting torrents
}

// file returns the torrent's row for one file index, or nil.
func (l *lockedRows) file(index int) *Download {
	for _, d := range l.torrent {
		if d.FileIndex == index {
			return d
		}
	}
	return nil
}

// lockForAdd takes every existing row the add may write, all at once. The hash
// is compared in lower case: rows of older releases have it as it was sent.
func (s *Store) lockForAdd(ctx context.Context, tx *dbutil.Tx, p AddParams) (*lockedRows, error) {
	if err := lockQueue(ctx, tx, p.UserID); err != nil {
		return nil, err
	}
	rows, err := tx.QueryContext(ctx, dlSelect+`WHERE user_id=? AND (lower(info_hash)=?
		OR (?::boolean AND status=? AND archived_at IS NULL)) ORDER BY id FOR UPDATE`,
		p.UserID, p.InfoHash, p.QueueTop, StatusQueued)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	list, err := scanSlice(rows)
	if err != nil {
		return nil, err
	}
	out := &lockedRows{}
	for i := range list {
		if d := &list[i]; strings.EqualFold(d.InfoHash, p.InfoHash) {
			out.torrent = append(out.torrent, d)
		} else {
			out.waiting = append(out.waiting, d)
		}
	}
	return out, nil
}
