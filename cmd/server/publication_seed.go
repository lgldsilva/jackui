package main

import (
	"context"
	"log"
	"log/slog"
	"time"

	"github.com/lgldsilva/jackui/internal/boundedfs"
	"github.com/lgldsilva/jackui/internal/publicationseed"
)

// publicationSeedEnabled: the seed-from-Drive reconciler runs only on the
// primary (the Drive mounts and the downloads worker live there), only with
// the publication pipeline composed.
func publicationSeedEnabled(deps *appDeps) bool {
	return deps.publication != nil && !deps.cfg.IsEdge() && deps.downloadsWkr != nil &&
		deps.downloadsStore != nil && deps.streamSrv != nil && deps.db != nil
}

// startPublicationSeed starts the reconciler that keeps seeding verified
// direct publications from their Drive copy when their owner asks.
func startPublicationSeed(deps *appDeps) {
	if !publicationSeedEnabled(deps) {
		return
	}
	intents, err := publicationseed.NewPGIntents(deps.db)
	if err != nil {
		log.Printf("Warning: seed from Drive disabled: %v", err)
		return
	}
	r := publicationSeedReconciler(deps, intents)
	r.Stall = seedStallWatch(deps, intents)
	runPublicationSeed(deps, r)
	slog.Info("publication: seeding from Drive enabled on this primary")
}

// publicationSeedReconciler asks the access policy about each owner before it
// starts a seed (nil Allowed with authentication off).
func publicationSeedReconciler(deps *appDeps, intents publicationseed.Intents) *publicationseed.Reconciler {
	return &publicationseed.Reconciler{Intents: intents, Downloads: deps.downloadsStore, Seeder: deps.streamSrv,
		Announce: func(ctx context.Context) error {
			_, err := deps.db.ExecContext(ctx, `INSERT INTO publication_seed_worker(node_id) VALUES ($1)
 ON CONFLICT(singleton) DO UPDATE SET node_id=EXCLUDED.node_id, seen_at=EXCLUDED.seen_at`, deps.publication.nodeID)
			return err
		},
		Lock: publicationseed.NewPGLock(deps.db), Roots: boundedfs.DriveMounts, Allowed: accessForPublication(deps).account}
}

// seedStallWatch warns through the in-app feed and Web Push; nil without them.
func seedStallWatch(deps *appDeps, intents *publicationseed.PGIntents) *publicationseed.StallWatch {
	if deps.pushSender == nil {
		return nil
	}
	return &publicationseed.StallWatch{List: intents.Stalled, Commit: intents.CommitStall, Push: deps.pushSender.SendCommitted, Notify: deps.pushSender, HostsMatch: deps.streamSrv.SeedTrackerHosts}
}

// runPublicationSeed runs r in the background and registers its stop.
func runPublicationSeed(deps *appDeps, r *publicationseed.Reconciler) {
	ctx, cancel := context.WithCancel(context.Background()) //NOSONAR: S2486 — cancel is owned by the cleanup registered below
	done := make(chan struct{})
	go func() {
		defer close(done)
		r.Run(ctx)
	}()
	deps.addCleanup(func() {
		cancel()
		select {
		case <-done:
		case <-time.After(publicationStopTimeout):
			slog.Warn("publication seed reconciler did not stop in time")
		}
	})
}
