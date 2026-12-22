package downloads

import (
	"context"
	"slices"
)

// sqlMoveToTop gives the torrent the place of the owner's first waiting torrent
// of the same priority and each of those the place of the next one, the last
// going to the end. The places held by other users do not change, and neither
// does the order of the torrents overtaken. Only rows already locked move.
const sqlMoveToTop = `
	WITH waiting AS (
		SELECT info_hash, MIN(COALESCE(queued_since, created_at)) AS place FROM downloads
		WHERE id = ANY(?) AND priority=?
		GROUP BY info_hash
	), shifted AS (
		SELECT info_hash, LEAD(place, 1, CURRENT_TIMESTAMP) OVER (ORDER BY place, info_hash) AS place FROM waiting
	), overtaken AS (
		UPDATE downloads d SET queued_since=s.place FROM shifted s
		WHERE d.id = ANY(?) AND d.priority=? AND d.info_hash=s.info_hash
	)
	UPDATE downloads SET stalls=0,
		queued_since=COALESCE((SELECT MIN(place) FROM waiting) - interval '1 microsecond', CURRENT_TIMESTAMP)
	WHERE id = ANY(?)`

// moveToTop moves the whole torrent, also when the request named none of its
// waiting files, and refreshes rows. A torrent that is running has no place to
// give, and neither has one with nothing left to wait for.
func (s *Store) moveToTop(ctx context.Context, x execer, have *lockedRows, rows []*Download) error {
	var waiting []*Download
	for _, d := range have.torrent {
		switch {
		case d.Archived():
		case d.Status == StatusDownloading:
			return nil
		case d.Status == StatusQueued:
			waiting = append(waiting, d)
		}
	}
	if len(waiting) == 0 {
		return nil
	}
	others, prio := rowIDs(have.waiting), topPriority(waiting)
	if _, err := x.ExecContext(ctx, sqlMoveToTop, others, prio, others, prio, rowIDs(waiting)); err != nil {
		return err
	}
	for i, d := range rows {
		got, err := s.getWith(ctx, x, d.UserID, d.ID)
		if err != nil {
			return err
		}
		rows[i] = got
	}
	return nil
}

// setPriority gives the priority to the whole torrent: it is one unit of the
// queue and runs with the strongest priority of its rows.
func setPriority(ctx context.Context, x execer, torrent []*Download, priority string) error {
	if priority == "" || len(torrent) == 0 {
		return nil
	}
	if _, err := x.ExecContext(ctx, `UPDATE downloads SET priority=? WHERE id = ANY(?) AND priority<>?`,
		priority, rowIDs(torrent), priority); err != nil {
		return err
	}
	for _, d := range torrent {
		d.Priority = priority
	}
	return nil
}

// topPriority is the strongest priority among rows, "" for none.
func topPriority(rows []*Download) string {
	if len(rows) == 0 {
		return ""
	}
	return slices.MaxFunc(rows, func(a, b *Download) int { return priorityBase(a.Priority) - priorityBase(b.Priority) }).Priority
}

func rowIDs(rows []*Download) []int64 {
	out := make([]int64, len(rows))
	for i, d := range rows {
		out[i] = int64(d.ID)
	}
	return out
}
