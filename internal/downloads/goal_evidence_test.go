package downloads

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/anacrolix/torrent/metainfo"
	"github.com/lgldsilva/jackui/internal/seedgoal"
	"github.com/lgldsilva/jackui/internal/streamer"
	"github.com/lgldsilva/jackui/internal/transfer"
)

func goalRow(t *testing.T, s *Store, index int) *Download {
	t.Helper()
	d, err := s.Create(t.Context(), Download{UserID: 1, InfoHash: strings.Repeat("a", 40), FileIndex: index, FileSize: 4, Name: "Pack", Magnet: "magnet:?tr=https://x.amigos-share.club/announce"})
	if err != nil {
		t.Fatal(err)
	}
	setDownloading(t, s, *d)
	return d
}

func TestGoalLifecycle(t *testing.T) {
	s := newTestStore(t)
	ctx := t.Context()
	d := goalRow(t, s, 0)
	if err := s.UpdateProgress(ctx, 1, d.ID, 2); err != nil {
		t.Fatal(err)
	}
	var level int
	if err := s.db.QueryRow("SELECT eligible FROM seed_goals").Scan(&level); err != nil || level != 1 {
		t.Fatal(err, level)
	}
	if _, err := s.StartMove(ctx, 1, d.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := s.FinishMove(ctx, 1, d.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := s.db.Exec("UPDATE seed_goals SET seeded_seconds=273600"); err != nil {
		t.Fatal(err)
	}
	e := goalRow(t, s, 1)
	if err := s.UpdateProgressBatch(ctx, []ProgressUpdate{{1, e.ID, 3}}); err != nil {
		t.Fatal(err)
	}
	check := func(seconds, gen, pending int, removed bool) {
		t.Helper()
		var ok bool
		err := s.db.QueryRow("SELECT seeded_seconds=? AND generation=? AND cardinality(pending)=? AND (removed_at IS NOT NULL)=? FROM seed_goals", seconds, gen, pending, removed).Scan(&ok)
		if err != nil || !ok {
			t.Fatal(err, seconds, gen, pending, removed)
		}
	}
	check(273600, 1, 1, false)
	if err := s.Delete(ctx, 1, e.ID); err != nil {
		t.Fatal(err)
	}
	check(273600, 1, 0, false)
	e = goalRow(t, s, 1)
	if _, err := s.StartMove(ctx, 1, e.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := s.CompleteGroup(ctx, []int{d.ID, e.ID}); err != nil {
		t.Fatal(err)
	}
	check(0, 2, 0, false)
	if _, _, err := s.RemoveTorrents(ctx, 1, []int{d.ID}, func([]Download) error { return nil }); err != nil {
		t.Fatal(err)
	}
	check(0, 2, 0, true)
}

func TestGoalRollback(t *testing.T) {
	for _, group := range []bool{false, true} {
		s := newTestStore(t)
		d := goalRow(t, s, -2)
		ctx := t.Context()
		if _, err := s.StartMove(ctx, 1, d.ID); err != nil {
			t.Fatal(err)
		}
		if _, err := s.db.Exec("ALTER TABLE seed_goals ADD CONSTRAINT force_failure CHECK(false) NOT VALID"); err != nil {
			t.Fatal(err)
		}
		tr := transfer.New()
		data := t.TempDir()
		w := NewWorker(WorkerConfig{Store: s, Streamer: streamer.NewForTesting(), DataDir: data, DownloadDir: t.TempDir(), Tracker: tr})
		if _, err := s.StartMove(ctx, 1, d.ID); err != nil {
			t.Fatal(err)
		}
		job := tr.Start("Pack", "download-move", 1, 4)
		if group {
			w.finishGroupMove(Group{}, "Pack", []groupMover{{row: *d}}, 4, job)
		} else {
			if err := os.Mkdir(filepath.Join(data, "Pack"), 0700); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(filepath.Join(data, "Pack", "file"), []byte("abcd"), 0600); err != nil {
				t.Fatal(err)
			}
			w.runCompletionMove(*d, "Pack", []string{"Pack/file"}, true, 4, job)
		}
		got, err := s.Get(ctx, 1, d.ID)
		if _, e := s.db.Exec("ALTER TABLE seed_goals DROP CONSTRAINT force_failure"); e != nil {
			t.Fatal(e)
		}
		if err != nil || got.Status != StatusMoving || job.Snapshot().Status != transfer.StatusFailed {
			t.Fatal(err, got, job.Snapshot())
		}
		if err := s.Delete(ctx, 1, d.ID); err != nil {
			t.Fatal(err)
		}
	}
}

func TestGoalInitialEvidence(t *testing.T) {
	s := newTestStore(t)
	ctx := t.Context()
	d := goalRow(t, s, 0)
	if _, err := s.StartMove(ctx, 1, d.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := s.FinishMove(ctx, 1, d.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := s.db.Exec("UPDATE seed_goals SET seeded_seconds=273600"); err != nil {
		t.Fatal(err)
	}
	e := goalRow(t, s, 1)
	w := seedgoal.Watch{DB: s.db.DB}
	if _, err := w.Tick(ctx, time.Now()); err != nil {
		t.Fatal(err)
	}
	if err := s.recordActivation(ctx, []Download{*e}, goalEvidence{complete: map[int]bool{e.ID: true}, total: 40}); err != nil {
		t.Fatal(err)
	}
	if err := s.UpdateProgress(ctx, 1, e.ID, 4); err != nil {
		t.Fatal(err)
	}
	// A later activation cannot replace the first verified observation.
	if err := s.recordActivation(ctx, []Download{*e}, goalEvidence{total: 40}); err != nil {
		t.Fatal(err)
	}
	if _, err := s.StartMove(ctx, 1, e.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := s.FinishMove(ctx, 1, e.ID); err != nil {
		t.Fatal(err)
	}
	var ok bool
	if err := s.db.QueryRow("SELECT seeded_seconds=273600 AND generation=1 AND torrent_bytes=40 AND cardinality(selected)=2 FROM seed_goals").Scan(&ok); err != nil || !ok {
		t.Fatal(err, ok)
	}
}

func TestGoalDeleteKeepsGrowthClock(t *testing.T) {
	s := newTestStore(t)
	ctx := t.Context()
	d := goalRow(t, s, 0)
	if err := s.UpdateProgress(ctx, 1, d.ID, 2); err != nil {
		t.Fatal(err)
	}
	if _, err := s.db.Exec("UPDATE seed_goals SET progress_at=now()-interval '5 hours'"); err != nil {
		t.Fatal(err)
	}
	if err := s.Delete(ctx, 1, d.ID); err != nil {
		t.Fatal(err)
	}
	var ok bool
	if err := s.db.QueryRow("SELECT stopped_since=progress_at AND removed_at>stopped_since FROM seed_goals").Scan(&ok); err != nil || !ok {
		t.Fatal(err, ok)
	}
}

func TestGoalRestartCannotProveInitial(t *testing.T) {
	now := time.Now()
	d := Download{ID: 4, StartedAt: new(now.Add(-time.Hour))}
	td := &trackedDL{whole: &fakeWhole{length: 4, completed: 4}}
	e := goalEvidence{complete: map[int]bool{}}
	e.initial(d, td)
	if e.complete[d.ID] {
		t.Fatal("restart promoted uncertain completion")
	}
	d.StartedAt = &now
	e.initial(d, td)
	if !e.complete[d.ID] {
		t.Fatal("lost verified first observation")
	}
}

func TestGoalZeroActivationSurvivesRestart(t *testing.T) {
	s := newTestStore(t)
	ctx := t.Context()
	d := goalRow(t, s, 0)
	finish := func(id int) {
		t.Helper()
		if _, err := s.StartMove(ctx, 1, id); err != nil {
			t.Fatal(err)
		}
		if _, err := s.FinishMove(ctx, 1, id); err != nil {
			t.Fatal(err)
		}
	}
	finish(d.ID)
	if _, err := s.db.Exec(`UPDATE seed_goals SET seeded_seconds=273600`); err != nil {
		t.Fatal(err)
	}
	extra := goalRow(t, s, 1)
	if err := s.recordActivation(ctx, []Download{*extra}, goalEvidence{total: 40}); err != nil {
		t.Fatal(err)
	}
	if err := s.recordActivation(ctx, []Download{*extra}, goalEvidence{total: 40, complete: map[int]bool{extra.ID: true}}); err != nil {
		t.Fatal(err)
	}
	finish(extra.ID)
	var ok bool
	if err := s.db.QueryRow(`SELECT generation=2 AND seeded_seconds=0 FROM seed_goals`).Scan(&ok); err != nil || !ok {
		t.Fatal(err, ok)
	}
}

func TestGoalAutoInitial(t *testing.T) {
	tor, release := receivedUnchecked(t)
	release()
	eventually(t, "verified files", func() bool { return (&trackedDL{whole: tor}).verified() })
	s := newTestStore(t)
	w := dlwNewWorker(t, s, t.TempDir(), t.TempDir())
	w.verifyFile = func(context.Context, metainfo.Hash, int) error { return nil }
	for _, index := range []int{FileIndexAuto, 1} {
		d, err := s.Create(t.Context(), Download{UserID: 1, InfoHash: tor.InfoHash().HexString(), FileIndex: index, Name: "Pack", Magnet: "magnet:?tr=https://amigos-share.club"})
		if err != nil {
			t.Fatal(err)
		}
		if err := s.SetStatus(t.Context(), 1, d.ID, StatusDownloading); err != nil {
			t.Fatal(err)
		}
		d, err = s.Get(t.Context(), 1, d.ID)
		if err != nil {
			t.Fatal(err)
		}
		g := Group{Key: grpKeyOf(*d), UserID: 1, Members: []Download{*d}}
		if index == FileIndexAuto {
			w.activateGoals(g.Members, tor)
		} else {
			w.adoptSiblings(withInitGen(t.Context(), w.registerGroupPending(g, func() {})), g, tor)
		}
		var ok bool
		if err := s.db.QueryRow(`SELECT ?=ANY(initial_complete) FROM seed_goals`, d.ID).Scan(&ok); err != nil || !ok {
			t.Fatal(index, err, ok)
		}
	}
}

func TestGoalPauseDuringMove(t *testing.T) {
	for _, kind := range []string{"whole", "pack"} {
		t.Run(kind, func(t *testing.T) {
			r := newMoveRig(t)
			entered, release := gateRename(t)
			var rows []Download
			if kind == "whole" {
				rows = []Download{r.startWhole(1)}
			} else {
				a, b := r.startPack()
				rows = []Download{a, b}
			}
			<-entered
			n, err := r.store.SetStatusForUser(t.Context(), 1, StatusPaused)
			close(release)
			r.settle()
			if err != nil || n != int64(len(rows)) {
				t.Fatal(n, err)
			}
			for _, d := range rows {
				got, err := r.store.Get(t.Context(), 1, d.ID)
				if err != nil || got.Status != StatusPaused {
					t.Errorf("pause lost: %v %v", got, err)
				}
			}
			r.wantSilent()
			if len(r.rec.calls()) != 0 {
				t.Fatal("pause treated as deletion")
			}
		})
	}
}
