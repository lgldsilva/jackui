package main

import (
	"context"
	"log/slog"
	"time"

	"github.com/lgldsilva/jackui/internal/publicationseed"
	"github.com/lgldsilva/jackui/internal/seedgoal"
)

func seedGoalsEnabled(d *appDeps) bool {
	return d.cfg != nil && !d.cfg.IsEdge() && d.db != nil && d.streamSrv != nil
}

func seedGoalWatch(d *appDeps) *seedgoal.Watch {
	w := &seedgoal.Watch{DB: d.db, Started: time.Now()}
	if !seedGoalsEnabled(d) {
		return w
	}
	if d.publication != nil && d.publication.progress != nil {
		w.Read = d.publication.progress.BytesRead
	}
	w.HiddenActive = activeFilter(d)
	w.Observe = func(wanted map[string]bool) map[string]seedgoal.Proof {
		loaded := d.streamSrv.LoadedTorrents()
		out := make(map[string]seedgoal.Proof, len(wanted))
		for hash := range wanted {
			if l, ok := loaded[hash]; ok {
				out[hash] = d.streamSrv.GoalProof(l)
			}
		}
		return out
	}
	return w
}

func startSeedGoals(d *appDeps) {
	if !seedGoalsEnabled(d) {
		return
	}
	ctx, cancel := context.WithCancel(context.Background())
	d.addCleanup(cancel)
	w := seedGoalWatch(d)
	lock := publicationseed.NamedLock(d.db, "jackui.seedgoal")
	go func() {
		timer := time.NewTicker(time.Minute)
		defer timer.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-timer.C:
				runGoalTick(ctx, d, w, lock)
			}
		}
	}()
}

func runGoalTick(ctx context.Context, d *appDeps, w *seedgoal.Watch, lock *publicationseed.PGLock) {
	release, ok, err := lock.TryLock(ctx)
	if err != nil {
		slog.Warn("seed goal election failed")
		return
	}
	if !ok {
		return
	}
	notices, err := w.Tick(ctx, time.Now())
	release()
	if err != nil {
		slog.Warn("seed goal transaction failed")
		return
	}
	if d.pushSender == nil {
		return
	}
	for _, n := range notices {
		if err := d.pushSender.SendCommitted(ctx, n.Owner, n.Title, n.Body, "", "/downloads"); err != nil {
			slog.Warn("seed goal push failed")
		}
	}
}
