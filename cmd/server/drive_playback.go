package main

import (
	"context"
	"log"
	"time"

	"github.com/lgldsilva/jackui/internal/downloads"
	"github.com/lgldsilva/jackui/internal/driveplayback"
)

// drivePathsEvery is how often the guard relearns where the Drive is mounted.
const drivePathsEvery = time.Minute

// newDrivePlayback guards what this node plays from a Drive copy, whether or
// not it publishes itself: the seeds are in the shared database.
func newDrivePlayback(deps *appDeps) *driveplayback.Guard {
	if deps.db == nil || deps.streamSrv == nil {
		return nil // no torrent route is registered, or a test without a database
	}
	store := deps.downloadsStore
	if store == nil {
		var err error
		if store, err = downloads.New(deps.db); err != nil {
			log.Fatalf("Drive playback guard: %v", err)
		}
	}
	g, err := driveplayback.New(driveplayback.Config{
		DB: deps.db, Streamer: deps.streamSrv, Downloads: store, Access: deps.access, Edge: deps.cfg.IsEdge(),
	})
	if err != nil {
		log.Fatalf("Drive playback guard: %v", err)
	}
	return g
}

func startDrivePlayback(deps *appDeps) {
	if deps.drivePlayback == nil {
		return
	}
	ctx, stop := context.WithCancel(context.Background())
	deps.addCleanup(stop)
	go deps.drivePlayback.Run(ctx, drivePathsEvery)
}
