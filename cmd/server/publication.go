package main

// Composition of the EXPERIMENTAL Drive publication pipeline
// (JACKUI_PUBLICATION_*). Built only on a primary with auth on and the flag
// set; the user routes publish completed torrent downloads, the admin
// routes manage destinations and grants, and a supervisor holds this node's
// lease and runs the worker.

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"io"
	"log"
	"log/slog"
	"net"
	"os"
	"path/filepath"
	"strconv"
	"sync"
	"time"

	"github.com/gin-gonic/gin"

	"github.com/lgldsilva/jackui/internal/auth"
	"github.com/lgldsilva/jackui/internal/config"
	"github.com/lgldsilva/jackui/internal/downloads"
	"github.com/lgldsilva/jackui/internal/handlers"
	"github.com/lgldsilva/jackui/internal/nodelease"
	"github.com/lgldsilva/jackui/internal/publicationbridge"
	"github.com/lgldsilva/jackui/internal/publicationdrive"
	"github.com/lgldsilva/jackui/internal/publicationintent"
	"github.com/lgldsilva/jackui/internal/publicationpiecesstream"
	"github.com/lgldsilva/jackui/internal/publicationrequest"
	"github.com/lgldsilva/jackui/internal/publicationworker"
)

const (
	publicationNodeTTL      = 30 * time.Second
	publicationIntentTTL    = 2 * time.Minute
	publicationAuthorizeTTL = 5 * time.Second
	publicationBodyCapacity = 256 << 20
	publicationMemory       = 64 << 20
	publicationStall        = 2 * time.Minute
	publicationStopTimeout  = 5 * time.Second
	publicationRestartWait  = 30 * time.Second
)

type publicationApp struct {
	registry *publicationdrive.Registry
	intents  *publicationintent.Store
	requests *publicationrequest.Service
	stager   *publicationbridge.Stager
	sup      publicationworker.SupervisorConfig

	// restartWait is the pause before a stopped supervisor starts again.
	restartWait time.Duration

	mu     sync.Mutex
	cancel context.CancelFunc
	done   chan struct{}
}

// newPublication composes the pipeline. streamDataDir is the streamer's
// DataDir (its cached .torrent files live in <DataDir>/.metainfo) and
// peerPort the node's own BitTorrent port, reached over loopback.
func newPublication(cfg *config.Config, db *sql.DB, streamDataDir string, peerPort int, torrents torrentActivator) (*publicationApp, error) {
	if cfg == nil || !cfg.Publication.Enabled {
		return nil, errors.New("publication: disabled")
	}
	p := cfg.Publication
	if err := p.Validate(cfg.Node, cfg.Auth.Enabled); err != nil {
		return nil, err
	}
	if db == nil || torrents == nil || peerPort <= 0 || peerPort > 65535 {
		return nil, errors.New("publication: needs the database, the torrent client and its peer port")
	}
	key, err := p.Key()
	if err != nil {
		return nil, err
	}
	metaDir, err := filepath.Abs(filepath.Join(streamDataDir, ".metainfo"))
	if err != nil {
		return nil, err
	}
	cacheRoot, err := ensureCacheRoot(p.CacheDir)
	if err != nil {
		return nil, err
	}
	intents, err := publicationintent.NewPostgresStore(db)
	if err != nil {
		return nil, err
	}
	journal, err := publicationintent.NewObservedDigestStore(db)
	if err != nil {
		return nil, err
	}
	authorizer, err := publicationdrive.NewSQLAuthorizer(db, publicationAuthorizeTTL)
	if err != nil {
		return nil, err
	}
	registry, err := publicationdrive.NewRegistry(db)
	if err != nil {
		return nil, err
	}
	state, err := publicationdrive.NewSQLStateStore(db, key)
	if err != nil {
		return nil, err
	}
	provider := &publicationdrive.Provider{State: state, EnableWrites: true,
		Tokens: &publicationdrive.RefreshTokenSource{ClientID: p.DriveClientID, ClientSecret: p.DriveClientSecret, RefreshToken: p.DriveRefreshToken}}
	guard, err := publicationdrive.NewSQLDestinationGuard(db, provider)
	if err != nil {
		return nil, err
	}
	provider.DestinationGuard = guard
	metainfo := publicationbridge.DirMetainfo{Dir: metaDir}
	stager, err := publicationbridge.New(publicationbridge.Config{NodeID: p.NodeID, Origins: intents, Metainfo: metainfo,
		Peers:     []string{net.JoinHostPort("127.0.0.1", strconv.Itoa(peerPort))},
		CacheRoot: cacheRoot, Capacity: publicationBodyCapacity, StallTimeout: publicationStall,
		Memory: publicationpiecesstream.NewMemoryBudget(publicationMemory)})
	if err != nil {
		return nil, err
	}
	dls, err := downloads.New(db)
	if err != nil {
		_ = stager.Close()
		return nil, err
	}
	requests, err := publicationrequest.New(publicationrequest.Config{NodeID: p.NodeID, Downloads: dls, Metainfo: metainfo,
		Authorizer: authorizer, Intents: intents})
	if err != nil {
		_ = stager.Close()
		return nil, err
	}
	nodes, err := nodelease.New(db)
	if err != nil {
		_ = stager.Close()
		return nil, err
	}
	app := &publicationApp{registry: registry, intents: intents, requests: requests, stager: stager}
	app.sup = publicationworker.SupervisorConfig{NodeID: p.NodeID, NodeTTL: publicationNodeTTL, Nodes: nodes,
		Worker: publicationworker.Config{Intents: intents, WorkerID: p.NodeID + "-publisher"},
		NewExecutor: func(lease nodelease.Lease) (publicationworker.Executor, error) {
			return &publicationintent.Executor{Store: intents, Provider: provider, Stager: noManifestStager{},
				ObservedStager: activatingStager{inner: stager, origins: intents, torrents: torrents}, ObservedDigests: journal, Authorizer: authorizer,
				LeaseTTL: publicationIntentTTL, Node: lease}, nil
		}}
	return app, nil
}

// initPublication composes and starts the pipeline when it is enabled. The
// config already refused an unsafe one at Load, so a failure here is fatal:
// an operator who turned it on must not get a server silently without it.
func initPublication(deps *appDeps) {
	if !deps.cfg.Publication.Enabled {
		return
	}
	if deps.streamSrv == nil {
		log.Fatalf("publication: needs the torrent client")
	}
	pub, err := newPublication(deps.cfg, deps.db, deps.streamCfg.DataDir, deps.streamSrv.ListenPort(), deps.streamSrv)
	if err != nil {
		log.Fatalf("publication: %v", err)
	}
	deps.publication = pub
	pub.start()
	deps.addCleanup(pub.close)
	slog.Warn("EXPERIMENTAL Drive publication enabled", "node", deps.cfg.Publication.NodeID)
}

// ensureCacheRoot creates the stager's directory (0700) and returns it with
// every symbolic link resolved, as the stager requires.
func ensureCacheRoot(dir string) (string, error) {
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return "", fmt.Errorf("publication: cache dir: %w", err)
	}
	return filepath.EvalSymlinks(dir)
}

// noManifestStager is the snapshot Stager the Executor requires: only
// torrent_v1_pieces intents are created here, so a manifest intent has no
// source on this node and is retried, never failed.
type noManifestStager struct{}

func (noManifestStager) Open(context.Context, string, string, string, string) (io.ReadCloser, error) {
	return nil, fmt.Errorf("%w: this node publishes torrent pieces intents only", publicationintent.ErrProviderCapability)
}

// start runs the supervisor in the background, starting it again after a
// pause whenever it stops on an error; close stops it.
func (a *publicationApp) start() {
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.cancel != nil {
		return
	}
	ctx, cancel := context.WithCancel(context.Background())
	a.cancel, a.done = cancel, make(chan struct{})
	wait := a.restartWait
	if wait <= 0 {
		wait = publicationRestartWait
	}
	go func() {
		defer close(a.done)
		for ctx.Err() == nil {
			if err := publicationworker.Supervise(ctx, a.sup); err != nil && ctx.Err() == nil {
				slog.Error("publication supervisor stopped; restarting", "err", err, "in", wait)
			}
			select {
			case <-ctx.Done():
			case <-time.After(wait):
			}
		}
	}()
}

// close stops the supervisor (which releases the node) and the stager.
func (a *publicationApp) close() {
	if a == nil {
		return
	}
	a.mu.Lock()
	cancel, done := a.cancel, a.done
	a.mu.Unlock()
	if cancel != nil {
		cancel()
		select {
		case <-done:
		case <-time.After(publicationStopTimeout):
			slog.Warn("publication supervisor did not stop in time")
		}
	}
	_ = a.stager.Close()
}

// registerPublicationRoutes mounts the pipeline's routes only when it was
// composed AND auth is on: the admin group is AdminOnly only with a token
// manager, and the user routes need a real caller.
func registerPublicationRoutes(api, adminAPI *gin.RouterGroup, deps *appDeps) {
	if deps.publication == nil || deps.tokenMgr == nil || deps.cfg.IsEdge() {
		return
	}
	handlers.RegisterPublicationAdmin(adminAPI, deps.publication.registry)
	handlers.RegisterPublicationUser(api, handlers.PublicationUserDeps{Publisher: deps.publication.requests,
		Intents: deps.publication.intents, Destinations: deps.publication.registry, UserOf: publicationUser})
}

// publicationUser is the signed-in caller; a paired device (TV) never
// publishes.
func publicationUser(c *gin.Context) (int64, bool) {
	claims, ok := auth.ClaimsFromCtx(c)
	if !ok || claims.AMR == auth.AMRDevice {
		return 0, false
	}
	return int64(claims.UserID), true
}
