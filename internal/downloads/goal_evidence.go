package downloads

import (
	"context"
	"log"
	"slices"
	"strings"
	"time"

	"github.com/anacrolix/torrent"
	"github.com/lgldsilva/jackui/internal/dbutil"
	"github.com/lgldsilva/jackui/internal/seedgoal"
	"github.com/lgldsilva/jackui/internal/streamer"
)

type goalEvidence struct {
	activation bool
	complete   map[int]bool
	total      int64
	scoped     bool
	files      map[int]int64
}

// A handle first observed after a restart cannot prove what was present
// when the original download started. Persist the first observation before
// any file is requested, including zero-byte observations.
var goalBoot = time.Now()

func (w *Worker) activateGoals(rows []Download, t *torrent.Torrent) {
	if w.store == nil || len(rows) == 0 {
		return
	}
	e := goalEvidence{total: t.Length(), scoped: streamer.GoalAnnounces(t), complete: map[int]bool{}}
	if !e.scoped && !slices.ContainsFunc(rows, func(d Download) bool { return seedgoal.Magnet(d.Magnet) || seedgoal.Magnet(d.ActiveMagnet) }) {
		return
	}
	files := t.Files()
	for _, d := range rows {
		// Use the same deterministic resolution as resolveFileIndex without
		// changing the row or requesting pieces during observation.
		if d.FileIndex == FileIndexAuto {
			d.FileIndex = pickBestFile(files)
		}
		td := &trackedDL{}
		switch {
		case d.IsWholeTorrent():
			td.whole = t
		case d.FileIndex >= 0 && d.FileIndex < len(files):
			td.file = files[d.FileIndex]
		}
		e.initial(d, td)
	}
	if err := w.store.recordActivation(w.writeCtx(), rows, e); err != nil {
		log.Printf("downloads: initial seed evidence unavailable for #%d", rows[0].ID)
	}
}

func (e *goalEvidence) initial(d Download, td *trackedDL) {
	if d.StartedAt == nil || !d.StartedAt.After(goalBoot) || d.BytesDownloaded != 0 {
		return
	}
	n, total, ok := td.progress()
	if ok && total > 0 && n == total && td.verified() {
		e.complete[d.ID] = true
	}
}

func (s *Store) recordActivation(ctx context.Context, rows []Download, e goalEvidence) error {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()
	e.activation = true
	if err := e.record(ctx, tx, rows, false); err != nil {
		return err
	}
	return tx.Commit()
}

func (e *goalEvidence) sample(d Download, td *trackedDL) {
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
			DownloadID: int64(d.ID), Activation: e.activation, Initial: e.complete[d.ID], Total: e.total, Files: e.files,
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
