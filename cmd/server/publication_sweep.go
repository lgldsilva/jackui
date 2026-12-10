package main

import (
	"context"
	"log/slog"
	"time"

	"github.com/lgldsilva/jackui/internal/publicationdrive"
)

const (
	// publicationSweepEvery spaces the cancel-orphan sweeps (#350).
	publicationSweepEvery = 15 * time.Minute
	// publicationSweepTimeout bounds one sweep.
	publicationSweepTimeout = 5 * time.Minute
)

type orphanSweeper interface {
	Sweep(ctx context.Context) (publicationdrive.SweepResult, error)
}

// runOrphanSweep sweeps the Drive files cancelled intents left, every
// interval, until ctx ends. Every node runs it: the sweep locks each intent
// with SKIP LOCKED, so two nodes never sweep the same one.
func runOrphanSweep(ctx context.Context, s orphanSweeper, every time.Duration) {
	t := time.NewTicker(every)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		}
		sctx, cancel := context.WithTimeout(ctx, publicationSweepTimeout)
		res, err := s.Sweep(sctx)
		cancel()
		switch {
		case err != nil && ctx.Err() == nil:
			slog.Warn("publication: cancel-orphan sweep failed", "err", err)
		case res.Trashed > 0 || res.Forgotten > 0 || res.Failed > 0:
			slog.Info("publication: cancel-orphan sweep", "trashed", res.Trashed, "forgotten", res.Forgotten, "failed", res.Failed)
		}
	}
}
