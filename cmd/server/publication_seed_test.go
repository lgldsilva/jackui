package main

import (
	"net/http"
	"testing"
	"time"

	"github.com/gin-gonic/gin"

	"github.com/lgldsilva/jackui/internal/access"
	"github.com/lgldsilva/jackui/internal/auth"
	"github.com/lgldsilva/jackui/internal/config"
	"github.com/lgldsilva/jackui/internal/downloads"
	"github.com/lgldsilva/jackui/internal/publicationseed"
	"github.com/lgldsilva/jackui/internal/push"
	"github.com/lgldsilva/jackui/internal/streamer"
)

// The reconciler runs only on a primary with publication and the downloads
// worker; an edge (no Drive mount, no worker) never seeds.
func TestPublicationSeedEnabledOnlyOnThePrimary(t *testing.T) {
	deps := authedDeps(t)
	if publicationSeedEnabled(deps) {
		t.Fatal("enabled without publication")
	}
	deps.publication = &publicationApp{}
	store, err := downloads.New(deps.db)
	if err != nil {
		t.Fatal(err)
	}
	deps.downloadsStore = store
	if publicationSeedEnabled(deps) {
		t.Fatal("enabled without the downloads worker")
	}
	deps.downloadsWkr = &downloads.Worker{}
	if !publicationSeedEnabled(deps) {
		t.Fatal("disabled on a primary with everything wired")
	}
	deps.cfg.Node = config.NodeConfig{Role: config.NodeRoleEdge}
	if publicationSeedEnabled(deps) {
		t.Fatal("enabled on an edge")
	}
}

// The reconciler stops with the server's cleanups.
func TestRunPublicationSeedStopsOnCleanup(t *testing.T) {
	deps := authedDeps(t)
	intents, err := publicationseed.NewPGIntents(deps.db)
	if err != nil {
		t.Fatal(err)
	}
	before := len(deps.cleanup)
	runPublicationSeed(deps, &publicationseed.Reconciler{Intents: intents, Interval: time.Hour})
	if len(deps.cleanup) != before+1 {
		t.Fatal("no cleanup registered")
	}
	stopped := make(chan struct{})
	go func() { deps.cleanup[before](); close(stopped) }()
	select {
	case <-stopped:
	case <-time.After(publicationStopTimeout + time.Second):
		t.Fatal("cleanup did not stop the reconciler")
	}
}

// The seed routes are mounted with the user routes (on either node).
func TestPublicationSeedRoutesAreMounted(t *testing.T) {
	gin.SetMode(gin.TestMode)
	deps := authedDeps(t)
	deps.cfg.Publication = publicationCfg(t)
	pub, err := newPublication(deps.cfg, deps.db, publicationHost{dataDir: t.TempDir(), peerPort: 42069, torrents: &fakeTorrents{}})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(pub.close)
	deps.publication = pub
	r := setupRouter(deps)
	user := sign(t, deps.tokenMgr.SignAccess, 5, auth.RoleUser)
	for _, m := range []string{http.MethodPost, http.MethodDelete} {
		if code := pubServe(t, r, m, "/api/publication/intents/pub-missing/seed", user); code != http.StatusNotFound {
			t.Fatalf("%s seed of an unknown intent: %d, want 404", m, code)
		}
	}
}

func TestPublicationSeedReconcilerAsksTheAccessPolicy(t *testing.T) {
	if publicationSeedReconciler(&appDeps{}, nil).Allowed != nil {
		t.Error("with authentication off there is no policy to ask")
	}
	if publicationSeedReconciler(&appDeps{access: &access.Service{}}, nil).Allowed == nil {
		t.Error("a seed would start without asking whether its owner may publish")
	}
}

func TestSeedStallWatchNeedsTheNotificationFeed(t *testing.T) {
	if seedStallWatch(&appDeps{}, nil) != nil {
		t.Fatal("watch without a feed")
	}
	if w := seedStallWatch(&appDeps{pushSender: &push.Sender{}, streamSrv: &streamer.Streamer{}}, nil); w == nil || w.Notify == nil || w.HostsMatch == nil {
		t.Fatalf("watch = %+v", w)
	}
}
