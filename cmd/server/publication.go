package main

// Composition of the EXPERIMENTAL Drive publication pipeline
// (JACKUI_PUBLICATION_*). Built on any node (primary or edge, each with its
// own node id) with auth on and the flag set; the user routes publish
// completed torrent downloads or files straight from the swarm, the admin
// routes manage destinations and grants, and a supervisor holds this node's
// lease and runs the worker on this node's own intents.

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
	"github.com/lgldsilva/jackui/internal/drivecrypt"
	"github.com/lgldsilva/jackui/internal/handlers"
	"github.com/lgldsilva/jackui/internal/nodelease"
	"github.com/lgldsilva/jackui/internal/publicationbatch"
	"github.com/lgldsilva/jackui/internal/publicationbridge"
	"github.com/lgldsilva/jackui/internal/publicationdrive"
	"github.com/lgldsilva/jackui/internal/publicationintent"
	"github.com/lgldsilva/jackui/internal/publicationnodes"
	"github.com/lgldsilva/jackui/internal/publicationpiecesstream"
	"github.com/lgldsilva/jackui/internal/publicationprogress"
	"github.com/lgldsilva/jackui/internal/publicationrequest"
	"github.com/lgldsilva/jackui/internal/publicationstream"
	"github.com/lgldsilva/jackui/internal/publicationworker"
)

const (
	publicationNodeTTL      = 30 * time.Second
	publicationIntentTTL    = 2 * time.Minute
	publicationAuthorizeTTL = 5 * time.Second
	publicationMemory       = 64 << 20
	publicationStall        = 2 * time.Minute
	publicationStopTimeout  = 5 * time.Second
	publicationRestartWait  = 30 * time.Second
)

type publicationApp struct {
	registry *publicationdrive.Registry
	intents  *publicationintent.Store
	requests *publicationrequest.Service
	// nodes lists the nodes a direct publication may be sent to; nil when
	// direct publication is off on this node.
	nodes    *publicationnodes.Store
	nodeID   string
	stagers  publicationStagers
	progress *publicationProgress
	// shared adds the other nodes' upload progress to this node's and
	// reports this node's (nil when the store could not be made).
	shared *sharedProgress
	// seeds turns seeding from Drive on/off, re-checking the owner's grant.
	seeds publicationintent.SeedRequests
	// files reads published files back from Drive for their owner.
	files *handlers.PublicationFiles
	sup   publicationworker.SupervisorConfig
	// sweeper trashes the Drive file a cancelled intent left (#350); nil: off.
	sweeper orphanSweeper
	// batches runs batch Drive requests (nil where direct publication is
	// off); stopBatches ends its jobs on close.
	batches     *publicationbatch.Runner
	stopBatches context.CancelFunc

	// restartWait is the pause before a stopped supervisor starts again.
	restartWait time.Duration

	mu     sync.Mutex
	cancel context.CancelFunc
	done   chan struct{}
}

// newPublication composes the pipeline. The node's own BitTorrent port
// (host.peerPort) is reached over loopback.
func newPublication(cfg *config.Config, db *sql.DB, host publicationHost) (*publicationApp, error) {
	streamDataDir, peerPort, torrents := host.dataDir, host.peerPort, host.torrents
	p, key, err := admitPublication(cfg, db, peerPort, torrents)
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
	st, err := openPublicationStores(db, key)
	if err != nil {
		return nil, err
	}
	st.authorizer.Policy = host.access.account
	sourceGuard, err := publicationSourceGuard(db, host.access)
	if err != nil {
		return nil, err
	}
	provider, err := newPublicationProvider(db, p, st.state)
	if err != nil {
		return nil, err
	}
	crypt, err := newCryptProvider(provider, p)
	if err != nil {
		return nil, err
	}
	metainfo := publicationbridge.DirMetainfo{Dir: metaDir}
	shared := announcePublicationNode(db, p)
	stagers, err := newPublicationStagers(p, st, stagerMetainfo{dir: metainfo, shared: shared, resolver: torrents}, cacheRoot, peerPort)
	if err != nil {
		return nil, err
	}
	requests, nodes, err := newPublicationRequests(db, cfg, metainfo, st, requestDeps{torrents: torrents, shared: shared, sourceAllowed: host.access.source})
	if err != nil {
		stagers.close()
		return nil, err
	}
	intents, journal, authorizer := st.intents, st.journal, st.authorizer
	progress := newPublicationProgress()
	local := activatingStager{inner: stagers.local, origins: intents, torrents: torrents,
		loadRecorded: recordedMagnets{db, torrents.ProtectedMagnet}.checked}
	observed := sourceRouter{local: local, progress: progress}
	if stagers.swarm != nil {
		observed.swarm = stagers.swarm
	}
	app := &publicationApp{registry: st.registry, intents: intents, requests: requests, stagers: stagers, progress: progress, nodeID: p.NodeID, nodes: directNodes(p, shared),
		seeds:   publicationintent.SeedRequests{Store: intents, Authorizer: authorizer},
		sweeper: &publicationdrive.OrphanSweeper{DB: db, Provider: provider},
		files:   &handlers.PublicationFiles{Intents: intents, Authorize: authorizer.Authorize, Encrypted: crypt.Encrypted, Open: crypt.OpenPlainAt}}
	app.sup = publicationworker.SupervisorConfig{NodeID: p.NodeID, NodeTTL: publicationNodeTTL, Nodes: nodes,
		Worker: publicationworker.Config{Intents: intents, WorkerID: p.NodeID + "-publisher",
			Throttled: driveThrottle, OnThrottle: recordThrottle(shared, p.NodeID)},
		NewExecutor: func(lease nodelease.Lease) (publicationworker.Executor, error) {
			return &publicationintent.Executor{Store: intents, Provider: crypt, Stager: noManifestStager{},
				ObservedStager: observed, ObservedDigests: journal, Authorizer: authorizer, SourceGuard: sourceGuard,
				LeaseTTL: publicationIntentTTL, Node: lease}, nil
		}}
	if share, serr := publicationprogress.New(db); serr == nil {
		app.shared = newSharedProgress(progress, share, p.NodeID)
	}
	if p.DirectEnabled() {
		batchCtx, stop := context.WithCancel(context.Background())
		app.batches, app.stopBatches = publicationbatch.New(batchCtx, publicationbatch.Config{}), stop
	}
	return app, nil
}

// publicationStagers are the node's two body sources: local reads a
// completed download through the node's own client (loopback peer), swarm
// (nil when direct publication is off) fetches straight from peers. Each
// owns its cache root.
type publicationStagers struct {
	local, swarm *publicationbridge.Stager
}

func (s publicationStagers) close() {
	_ = s.local.Close()
	if s.swarm != nil {
		_ = s.swarm.Close()
	}
}

func newPublicationStagers(p config.PublicationConfig, st publicationStores, meta stagerMetainfo, cacheRoot string, peerPort int) (publicationStagers, error) {
	base := publicationbridge.Config{NodeID: p.NodeID, Origins: st.intents, Metainfo: meta.dir, Checkpoints: st.checkpoints,
		CheckpointAlign: drivecrypt.BlockSize, CacheRoot: cacheRoot, Capacity: p.CacheBytes(), StallTimeout: publicationStall,
		Memory: publicationpiecesstream.NewMemoryBudget(publicationMemory)}
	local := base
	local.Peers = []string{net.JoinHostPort("127.0.0.1", strconv.Itoa(peerPort))}
	ls, err := publicationbridge.New(local)
	if err != nil {
		return publicationStagers{}, err
	}
	if !p.DirectEnabled() {
		return publicationStagers{local: ls}, nil
	}
	swarmRoot, err := ensureCacheRoot(filepath.Join(cacheRoot, "swarm"))
	if err != nil {
		_ = ls.Close()
		return publicationStagers{}, err
	}
	sc := publicationstream.DefaultSwarmConfig()
	sc.ListenPort = p.SwarmPort
	swarm := base
	swarm.CacheRoot, swarm.Swarm = swarmRoot, &sc
	swarm.Metainfo = meta.swarm()
	swarm.IdleTTL = 2 * time.Minute
	ss, err := publicationbridge.New(swarm)
	if err != nil {
		_ = ls.Close()
		return publicationStagers{}, err
	}
	return publicationStagers{local: ls, swarm: ss}, nil
}

// admitPublication runs newPublication's checks that create nothing: the
// flag, the config's own validation, the dependencies and the state key.
func admitPublication(cfg *config.Config, db *sql.DB, peerPort int, torrents torrentActivator) (config.PublicationConfig, []byte, error) {
	if cfg == nil || !cfg.Publication.Enabled {
		return config.PublicationConfig{}, nil, errors.New("publication: disabled")
	}
	p := cfg.Publication
	if err := p.Validate(cfg.Node, cfg.Auth.Enabled); err != nil {
		return config.PublicationConfig{}, nil, err
	}
	if db == nil || torrents == nil || peerPort <= 0 || peerPort > 65535 {
		return config.PublicationConfig{}, nil, errors.New("publication: needs the database, the torrent client and its peer port")
	}
	key, err := p.Key()
	if err != nil {
		return config.PublicationConfig{}, nil, err
	}
	return p, key, nil
}

// publicationStores are the pipeline's PostgreSQL stores.
type publicationStores struct {
	intents    *publicationintent.Store
	journal    *publicationintent.ObservedDigestStore
	authorizer *publicationdrive.SQLAuthorizer
	registry   *publicationdrive.Registry
	state      *publicationdrive.SQLStateStore
	// checkpoints are the resume checkpoints of upload passes (#350).
	checkpoints *publicationintent.ResumeCheckpointStore
}

// openPublicationStores opens the stores in a fixed order and stops at the
// first that fails.
func openPublicationStores(db *sql.DB, key []byte) (publicationStores, error) {
	var st publicationStores
	var err error
	if st.intents, err = publicationintent.NewPostgresStore(db); err != nil {
		return publicationStores{}, err
	}
	if st.journal, err = publicationintent.NewObservedDigestStore(db); err != nil {
		return publicationStores{}, err
	}
	if st.authorizer, err = publicationdrive.NewSQLAuthorizer(db, publicationAuthorizeTTL); err != nil {
		return publicationStores{}, err
	}
	if st.registry, err = publicationdrive.NewRegistry(db); err != nil {
		return publicationStores{}, err
	}
	if st.state, err = publicationdrive.NewSQLStateStore(db, key); err != nil {
		return publicationStores{}, err
	}
	if st.checkpoints, err = publicationintent.NewResumeCheckpointStore(db); err != nil {
		return publicationStores{}, err
	}
	return st, nil
}

// newCryptProvider wraps the Drive provider so destinations marked encrypted
// get rclone crypt objects; without a password those uploads are refused.
func newCryptProvider(inner *publicationdrive.Provider, p config.PublicationConfig) (*publicationdrive.CryptProvider, error) {
	guard, ok := inner.DestinationGuard.(*publicationdrive.SQLDestinationGuard)
	if !ok {
		return nil, errors.New("publication: crypt needs the SQL destination guard")
	}
	cp := &publicationdrive.CryptProvider{UploadProvider: inner, Encrypted: guard.Encrypted}
	if p.CryptPassword != "" {
		c, err := drivecrypt.New(p.CryptPassword, p.CryptSalt)
		if err != nil {
			return nil, err
		}
		cp.Cipher = c
	}
	return cp, nil
}

// newPublicationProvider is the write-enabled Drive provider, guarded by the
// destinations table.
func newPublicationProvider(db *sql.DB, p config.PublicationConfig, state *publicationdrive.SQLStateStore) (*publicationdrive.Provider, error) {
	provider := &publicationdrive.Provider{State: state, EnableWrites: true,
		Tokens: &publicationdrive.RefreshTokenSource{ClientID: p.DriveClientID, ClientSecret: p.DriveClientSecret, RefreshToken: p.DriveRefreshToken}}
	guard, err := publicationdrive.NewSQLDestinationGuard(db, provider)
	if err != nil {
		return nil, err
	}
	provider.DestinationGuard = guard
	return provider, nil
}

// newPublicationRequests builds the user request service and the node lease
// store; the caller closes the stager when it fails.
func newPublicationRequests(db *sql.DB, cfg *config.Config, metainfo publicationbridge.DirMetainfo, st publicationStores, deps requestDeps) (*publicationrequest.Service, *nodelease.Store, error) {
	p := cfg.Publication
	dls, err := downloads.New(db)
	if err != nil {
		return nil, nil, err
	}
	rc := publicationrequest.Config{NodeID: p.NodeID, Downloads: dls, Metainfo: metainfo, SourceAllowed: deps.sourceAllowed,
		Authorizer: st.authorizer, Intents: st.intents, UserFolder: st.registry.UserFolder, RefusePrivate: p.RefusesPrivate(cfg.Node), DirectOnly: cfg.IsEdge(),
		Protected: deps.torrents.ProtectedTorrent, CheckRecorded: recordedMagnets{db, deps.torrents.ProtectedMagnet}.check}
	nodes, err := nodelease.New(db)
	if err != nil {
		return nil, nil, err
	}
	if p.DirectEnabled() {
		rc.Resolver = deps.torrents
		if deps.shared != nil {
			rc.Nodes = deps.shared
		}
	}
	requests, err := publicationrequest.New(rc)
	if err != nil {
		return nil, nil, err
	}
	return requests, nodes, nil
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
	pub, err := newPublication(deps.cfg, deps.db, publicationHost{dataDir: deps.streamCfg.DataDir, peerPort: deps.streamSrv.ListenPort(),
		torrents: deps.streamSrv, access: accessForPublication(deps)})
	if err != nil {
		log.Fatalf("publication: %v", err)
	}
	deps.publication = pub
	pub.start()
	deps.addCleanup(pub.close)
	startPublicationSeed(deps)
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
	var wg sync.WaitGroup
	if a.sweeper != nil {
		wg.Add(1)
		go func() {
			defer wg.Done()
			runOrphanSweep(ctx, a.sweeper, publicationSweepEvery)
		}()
	}
	if a.shared != nil {
		wg.Add(1)
		go func() {
			defer wg.Done()
			a.shared.run(ctx, progressFlushEvery)
		}()
	}
	wg.Add(1)
	go func() {
		wg.Wait()
		close(a.done)
	}()
	go func() {
		defer wg.Done()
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
	if a.stopBatches != nil {
		// Cancelled jobs end at their next file; wait so none is still
		// inside a transaction when the pool closes.
		a.stopBatches()
		a.batches.Wait()
	}
	a.stagers.close()
}

// registerPublicationRoutes mounts the pipeline's routes only when it was
// composed AND auth is on: the admin group is AdminOnly only with a token
// manager, and the user routes need a real caller.
func registerPublicationRoutes(api, adminAPI *gin.RouterGroup, deps *appDeps) {
	if deps.publication == nil || deps.tokenMgr == nil {
		return
	}
	handlers.RegisterPublicationAdmin(adminAPI, deps.publication.registry)
	var primary handlers.PublicationProgress
	var packTorrents handlers.PackTorrents
	if !deps.cfg.IsEdge() && deps.streamSrv != nil {
		packTorrents = deps.streamSrv
	}
	if !deps.cfg.IsEdge() && deps.publication.progress != nil {
		primary = deps.publication.progress
	}
	handlers.RegisterPublicationUser(api, handlers.PublicationUserDeps{PrimaryProgress: primary, Publisher: deps.publication.requests,
		Intents: deps.publication.intents, Destinations: deps.publication.registry, Progress: deps.publication.userProgress(),
		Seeds: deps.publication.seeds, Archive: limitsArchive{deps.publication.intents, deps.downloadsStore}, UserOf: publicationUser, Files: deps.publication.files,
		Nodes: publicationNodesOf(deps.publication.nodes), NodeID: deps.publication.nodeID, Curtain: publicationCurtainOf(deps),
		Packs: deps.publication.intents, PackTorrents: packTorrents, Throttles: publicationThrottlesOf(deps.publication.nodes),
		Batches: publicationBatches(deps.publication.requests, deps.publication.batches)})
}

// publicationCurtainOf is the curtain over the Drive listings: the one the file
// manager applies to the same publications.
func publicationCurtainOf(deps *appDeps) handlers.PublicationCurtain {
	m := managerFilesDepsOf(deps)
	return handlers.PublicationCurtain{Hidden: m.Hidden, Downloads: m.Downloads, Intents: deps.publication.intents,
		Destinations: m.Destinations, Known: m.Known, Relay: deps.edgeRelay, HidesAny: handlers.HidesAnything(deps.streamSrv)}
}

// userProgress is what the user routes report: every node's progress when
// it is shared, else this node's own.
func (a *publicationApp) userProgress() handlers.PublicationProgress {
	if a.shared != nil {
		return a.shared
	}
	return a.progress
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
