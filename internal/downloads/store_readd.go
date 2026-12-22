package downloads

import (
	"cmp"
	"context"
)

// readd applies a new request to a row the user already has, mutating row to
// match: a paused or failed one goes back to the queue, and what the request
// names wins. What it leaves out stays: the category names the folder a
// download completes into, and the *arr promote folder with it.
func readd(ctx context.Context, x execer, row *Download, p AddParams) error {
	if err := handToArr(ctx, x, row, p); err != nil {
		return err
	}
	if err := readdStatus(ctx, x, row, p.Paused); err != nil {
		return err
	}
	next := *row
	next.Tracker, next.Category = cmp.Or(p.Tracker, row.Tracker), cmp.Or(p.Category, row.Category)
	next.Priority = cmp.Or(p.Priority, row.Priority)
	if p.SeedAfter != nil && row.Status != StatusCompleted {
		next.SeedAfter = *p.SeedAfter
	}
	if next == *row {
		return nil
	}
	_, err := x.ExecContext(ctx, `UPDATE downloads SET tracker=?, category=?, priority=?, seed_after=? WHERE id=?`,
		next.Tracker, next.Category, next.Priority, next.SeedAfter, row.ID)
	if err == nil {
		*row = next
	}
	return err
}

// readdStatus never jumps straight to downloading: the scheduler honors the
// active limit.
func readdStatus(ctx context.Context, x execer, row *Download, paused bool) error {
	if row.Status == StatusPaused || row.Status == StatusFailed {
		status := StatusQueued
		if paused {
			status = StatusPaused
		}
		if _, err := x.ExecContext(ctx, `UPDATE downloads SET status=?, error='', queued_since=CURRENT_TIMESTAMP WHERE id=?`, status, row.ID); err != nil {
			return err
		}
		row.Status, row.Error = status, ""
		return nil
	}
	if !paused {
		return nil
	}
	// The worker may finish the row meanwhile, and a finished one is not paused.
	res, err := x.ExecContext(ctx, `UPDATE downloads SET status=? WHERE id=? AND status NOT IN (?, ?)`,
		StatusPaused, row.ID, StatusCompleted, StatusFailed)
	if err != nil {
		return err
	}
	n, err := res.RowsAffected()
	if n > 0 {
		row.Status = StatusPaused
	}
	return err
}

// handToArr gives a waiting watchlist row to the *arr that now asks for the
// torrent, with the *arr's category: both use the whole-torrent row, and only
// an *arr one completes in its folder with its file names untouched. A row that
// already has a destination stays its owner's: the *arr deletes what it imported.
func handToArr(ctx context.Context, x execer, row *Download, p AddParams) error {
	if p.Source != SourceArr || row.Source != SourceWatchlist {
		return nil
	}
	res, err := x.ExecContext(ctx, `UPDATE downloads SET source=?, category=?
		WHERE id=? AND source=? AND status<>? AND COALESCE(completion_dest, '')=''`,
		SourceArr, p.Category, row.ID, SourceWatchlist, StatusCompleted)
	if err != nil {
		return err
	}
	n, err := res.RowsAffected()
	if n > 0 {
		row.Source, row.Category = SourceArr, p.Category
	}
	return err
}
