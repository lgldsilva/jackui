package main

// Wiring of the watch folder (issue #392): JACKUI_WATCH_* on an
// authenticated primary. Off by default; a misconfigured alias only fails
// its own items.

import (
	"context"

	"errors"
	"fmt"
	"log"
	"path/filepath"
	"time"

	"github.com/gin-gonic/gin"

	"github.com/lgldsilva/jackui/internal/auth"
	"github.com/lgldsilva/jackui/internal/config"
	"github.com/lgldsilva/jackui/internal/handlers"
	"github.com/lgldsilva/jackui/internal/publicationintent"
	"github.com/lgldsilva/jackui/internal/publicationrequest"
	"github.com/lgldsilva/jackui/internal/watchfolder"
)

func initWatchFolder(deps *appDeps) {
	wc := deps.cfg.Watch
	if !wc.Enabled {
		return
	}
	switch {
	case deps.cfg.IsEdge():
		log.Printf("Watch folder: disabled on edge node (only the primary reads it)")
		return
	case !deps.cfg.Auth.Enabled || deps.authStore == nil || deps.downloadsStore == nil || deps.streamSrv == nil || deps.db == nil:
		log.Printf("Watch folder: needs auth, the downloads queue and the torrent client; disabled")
		return
	}
	aliases, err := wc.Aliases()
	if err != nil {
		log.Printf("Watch folder: %v; disabled", err)
		return
	}
	owner := ownerLookup(deps.authStore, wc.Owner)
	ownerID, oerr := owner(context.Background())
	if oerr != nil {
		log.Printf("Watch folder: owner not usable yet (%v); local aliases are checked against the owner at start", oerr)
	}
	cfg := watchfolder.Config{
		Root: filepath.Join(wc.Root, "torrents"), Interval: time.Duration(wc.Interval()) * time.Second,
		Aliases: resolveWatchAliases(aliases, deps.destinations, ownerID, oerr == nil),
		Owner:   owner, Ledger: watchfolder.NewLedger(deps.db), Lock: watchfolder.NewPGLock(deps.db),
		Downloads: deps.downloadsStore, Metainfo: deps.streamSrv, Drive: watchDrive(deps.publication),
	}
	if deps.destinations != nil {
		cfg.Resolve = watchResolve(deps.destinations)
	}
	if deps.pushSender != nil {
		cfg.Notify = deps.pushSender // never a typed-nil interface
	}
	startWatchWorker(deps, cfg, len(aliases))
}

func startWatchWorker(deps *appDeps, cfg watchfolder.Config, n int) {
	w, err := watchfolder.New(cfg)
	if err != nil {
		log.Printf("Watch folder: %v; disabled", err)
		return
	}
	w.Start()
	deps.addCleanup(w.Stop)
	log.Printf("Watch folder: polling every %s, %d alias(es)", cfg.Interval, n)
}

// ownerLookup resolves the owner each scan: a disabled or deleted owner
// stops the watcher until fixed.
func ownerLookup(store *auth.Store, username string) func(context.Context) (int, error) {
	return func(ctx context.Context) (int, error) {
		u, err := store.GetUserByUsername(ctx, username)
		switch {
		case err != nil:
			return 0, err
		case u == nil:
			return 0, errors.New("JACKUI_WATCH_OWNER names no user")
		case u.Status != auth.StatusActive && u.Status != auth.StatusLegacyActive:
			return 0, errors.New("JACKUI_WATCH_OWNER is not an active user")
		}
		return u.ID, nil
	}
}

// resolveWatchAliases checks every local alias against the owner's download
// destinations at start, to log a misconfiguration early. The worker checks
// again for every item (Config.Resolve), so an owner fixed later needs no
// restart; until then the alias' items fail destination_invalid.
func resolveWatchAliases(in map[string]config.WatchAlias, dests *handlers.DestinationService, ownerID int, ownerOK bool) map[string]watchfolder.Alias {
	out := make(map[string]watchfolder.Alias, len(in))
	for name, a := range in {
		wa := watchfolder.Alias{Name: name, Kind: a.Kind, Account: a.Account, Logical: a.Destination, Node: a.Node}
		if a.Kind == config.WatchKindLocal {
			// Keep the CONFIGURED base: the worker re-resolves it per item.
			wa.Base, wa.Subdir = a.Base, a.Subdir
			wa.BadDest = dests == nil || !ownerOK
			if !wa.BadDest {
				base, _, err := dests.Resolve(ownerID, a.Base, a.Subdir)
				wa.BadDest = err != nil || base == ""
			}
			if wa.BadDest {
				log.Printf("Watch folder: alias %q: base is not one of the owner's download destinations; its items will fail", name)
			}
		}
		out[name] = wa
	}
	return out
}

// watchResolve is the destination check as the watch folder asks it: a check
// that could not be made keeps the dropped file waiting instead of failing it.
func watchResolve(dests *handlers.DestinationService) func(owner int, base, subdir string) (string, string, error) {
	return func(owner int, base, subdir string) (string, string, error) {
		b, sub, err := dests.Resolve(owner, base, subdir)
		if errors.Is(err, handlers.ErrDestinationUnavailable) {
			err = fmt.Errorf("%w: %w", watchfolder.ErrDestinationUnknown, err)
		}
		return b, sub, err
	}
}

// watchDrive runs a Drive batch synchronously; nil when Drive publication
// is off on this node.
func watchDrive(pub *publicationApp) watchfolder.DriveFunc {
	if pub == nil || pub.requests == nil {
		return nil
	}
	return func(ctx context.Context, user int64, r publicationrequest.DirectBatchRequest, seed bool) (publicationrequest.BatchProgress, error) {
		b, err := pub.requests.PrepareDirectBatch(ctx, user, r)
		if err != nil {
			return publicationrequest.BatchProgress{}, err
		}
		var each func(publicationintent.Intent)
		if seed && pub.seeds.Store != nil {
			each = func(in publicationintent.Intent) { handlers.RequestSeedQuietly(ctx, pub.seeds, user, in) }
		}
		return b.Run(ctx, nil, each)
	}
}

// registerWatchRoutes mounts the held list of the Downloads page on a node
// with JACKUI_WATCH_ENABLED (an edge too: it only reads and flips ledger
// rows in the shared database; the primary's scanner runs what is started).
func registerWatchRoutes(api *gin.RouterGroup, deps *appDeps) {
	if deps.db == nil || !deps.cfg.Auth.Enabled || !deps.cfg.Watch.Enabled {
		return
	}
	held := watchfolder.NewLedger(deps.db)
	api.GET("/watch/held", handlers.WatchHeldList(held))
	api.POST("/watch/held/:id/start", handlers.WatchHeldStart(held))
	api.DELETE("/watch/held/:id", handlers.WatchHeldDiscard(held))
}
