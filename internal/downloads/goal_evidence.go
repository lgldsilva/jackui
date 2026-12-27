package downloads

import (
	"context"
	"strings"

	"github.com/anacrolix/torrent"
	"github.com/lgldsilva/jackui/internal/dbutil"
	"github.com/lgldsilva/jackui/internal/seedgoal"
	"github.com/lgldsilva/jackui/internal/streamer"
)

type goalEvidence struct {
	complete map[int]bool
	total    int64
	scoped   bool
	files    map[int]int64
}

func (w *Worker) initialGoal(td *trackedDL, total int64) bool {
	w.mu.Lock()
	defer w.mu.Unlock()
	return total > 0 && td.lastProgressBytes == total && td.lastProgressAt == td.startedAt && !td.startedAt.IsZero()
}

func (e *goalEvidence) sample(d Download, td *trackedDL, initial bool) {
	if initial && d.BytesDownloaded == 0 {
		if e.complete == nil {
			e.complete = map[int]bool{}
		}
		e.complete[d.ID] = true
	}
	if td.torrent == nil || e.total > 0 {
		return
	}
	e.total = td.torrent.Length()
	e.scoped = streamer.GoalAnnounces(td.torrent)
	if d.FileIndex == FileIndexWholeTorrent && (e.scoped || seedgoal.Magnet(d.Magnet) || seedgoal.Magnet(d.ActiveMagnet)) {
		e.files = wholeProgress(td.torrent)
	}
}

func wholeProgress(t *torrent.Torrent) map[int]int64 {
	progress := map[int]int64{}
	info := t.Info()
	if info == nil {
		return nil
	}
	layout := info.UpvertedFiles()
	for i, f := range t.Files() {
		if i < len(layout) && !strings.Contains(layout[i].Attr, "p") {
			progress[i] = min(f.BytesCompleted(), f.Length())
		}
	}
	return progress
}

func recordGoals(ctx context.Context, tx *dbutil.Tx, rows []Download, gone bool) error {
	return goalEvidence{}.record(ctx, tx, rows, gone)
}

func (e goalEvidence) record(ctx context.Context, tx *dbutil.Tx, rows []Download, gone bool) error {
	changes := make([]seedgoal.Source, 0, len(rows))
	for _, d := range rows {
		if d.KeepSeeding {
			continue
		}
		changes = append(changes, seedgoal.Source{
			Key:        seedgoal.Key{Owner: int64(d.UserID), Hash: strings.ToLower(d.InfoHash)},
			DownloadID: int64(d.ID), Initial: e.complete[d.ID], Total: e.total, Files: e.files,
			Index: d.FileIndex, Size: d.FileSize, Bytes: d.BytesDownloaded,
			Started: d.StartedAt, Completed: d.CompletedAt, Done: d.Status == StatusCompleted, Linked: d.Linked,
			Gone: gone, Scoped: e.scoped || seedgoal.Magnet(d.Magnet) || seedgoal.Magnet(d.ActiveMagnet),
		})
	}
	return seedgoal.Record(ctx, tx.Tx, changes, nil)
}

func changedGoals(ctx context.Context, tx *dbutil.Tx, ids []int) error {
	return goalEvidence{}.changed(ctx, tx, ids)
}

func (e goalEvidence) changed(ctx context.Context, tx *dbutil.Tx, ids []int) error {
	if len(ids) == 0 {
		return nil
	}
	rows, err := listStrict(ctx, tx, "WHERE id = ANY(?) AND NOT keep_seeding", ids)
	if err != nil {
		return err
	}
	return e.record(ctx, tx, rows, false)
}
