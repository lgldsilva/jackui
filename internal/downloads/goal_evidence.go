package downloads

import (
	"context"
	"github.com/lgldsilva/jackui/internal/dbutil"
	"github.com/lgldsilva/jackui/internal/seedgoal"
	"strings"
)

func recordGoals(ctx context.Context, tx *dbutil.Tx, rows []Download, gone bool) error {
	changes := make([]seedgoal.Source, 0, len(rows))
	for _, d := range rows {
		if d.KeepSeeding {
			continue
		}
		changes = append(changes, seedgoal.Source{Key: seedgoal.Key{Owner: int64(d.UserID), Hash: strings.ToLower(d.InfoHash)}, Index: d.FileIndex, Size: d.FileSize, Bytes: d.BytesDownloaded, Started: d.StartedAt, Completed: d.CompletedAt, Done: d.Status == StatusCompleted, Linked: d.Linked, Gone: gone, Scoped: seedgoal.Magnet(d.Magnet) || seedgoal.Magnet(d.ActiveMagnet)})
	}
	return seedgoal.Record(ctx, tx.Tx, changes, nil)
}
func changedGoals(ctx context.Context, tx *dbutil.Tx, ids []int) error {
	if len(ids) == 0 {
		return nil
	}
	rows, err := listStrict(ctx, tx, "WHERE id = ANY(?) AND NOT keep_seeding", ids)
	if err != nil {
		return err
	}
	return recordGoals(ctx, tx, rows, false)
}
