package main

import (
	"context"
	"log"
	"time"

	"github.com/lgldsilva/jackui/internal/torrenttotals"
)

// torrentTotalsStopTimeout leaves the rest of the cleanup budget to the others
// when the torrent client is stuck.
const torrentTotalsStopTimeout = 7 * time.Second

// startTorrentTotals records what each torrent moves on this node, primary or
// edge. Its cleanup runs before the streamer's (cleanups run in reverse
// order), so the last measurements are written while the torrents still exist.
func startTorrentTotals(deps *appDeps) {
	if deps.streamSrv == nil {
		return
	}
	store, err := torrenttotals.New(deps.db)
	if err != nil {
		log.Printf("Warning: torrent totals disabled: %v", err)
		return
	}
	rec := torrenttotals.NewRecorder(torrenttotals.FromStreamer(deps.streamSrv), store)
	deps.torrentTotals = rec
	ctx, cancel := context.WithCancel(context.Background()) // NOSONAR: go:S8188 — cancelled by the cleanup below, as the recorder outlives this function
	done := make(chan struct{})
	go func() {
		defer close(done)
		rec.Run(ctx)
	}()
	deps.addCleanup(func() {
		cancel()
		select {
		case <-done:
		case <-time.After(torrentTotalsStopTimeout):
			log.Printf("torrent totals: the last measurements were not written in time")
		}
	})
}
