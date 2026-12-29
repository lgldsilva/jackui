package main

import (
	"context"
	"log"
	"time"

	"github.com/lgldsilva/jackui/internal/downloads"
	"github.com/lgldsilva/jackui/internal/driveplayback"
	"github.com/lgldsilva/jackui/internal/handlers"
)

// drivePathsEvery is how often the guard relearns where the Drive is mounted.
const drivePathsEvery = time.Minute

// drivePlayback guards what this node plays from a Drive copy, whether or not it
// publishes itself: the seeds are in the shared database. The router and the TV share one guard: it remembers what is being played.
func drivePlayback(deps *appDeps) *driveplayback.Guard {
	if deps.drivePlayback == nil {
		deps.drivePlayback = newDrivePlayback(deps)
	}
	return deps.drivePlayback
}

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

// activeFilter hides other accounts' private Drive copies from the list of
// active torrents; nil when auth is off.
func activeFilter(deps *appDeps) handlers.ActiveFilter {
	if deps.drivePlayback == nil {
		return nil
	}
	return deps.drivePlayback.HiddenActive
}

func startDrivePlayback(deps *appDeps) {
	if deps.drivePlayback == nil {
		return
	}
	ctx, stop := context.WithCancel(context.Background())
	deps.addCleanup(stop)
	go deps.drivePlayback.Run(ctx, drivePathsEvery)
}
