package main

import (
	"context"
	"encoding/base64"
	"errors"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"sync/atomic"
	"testing"
	"time"

	"github.com/gin-gonic/gin"

	"github.com/lgldsilva/jackui/internal/auth"
	"github.com/lgldsilva/jackui/internal/config"
	"github.com/lgldsilva/jackui/internal/dbtest"
	"github.com/lgldsilva/jackui/internal/nodelease"
	"github.com/lgldsilva/jackui/internal/publicationworker"
)

func publicationCfg(t *testing.T) config.PublicationConfig {
	t.Helper()
	cache, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	return config.PublicationConfig{Enabled: true, NodeID: "node-pubwire", DriveClientID: "cid", DriveClientSecret: "csecret",
		DriveRefreshToken: "rtoken", StateKey: base64.StdEncoding.EncodeToString(make([]byte, 32)), CacheDir: filepath.Join(cache, "publication")}
}

// authedDeps is a primary router with auth on over an isolated database.
func authedDeps(t *testing.T) *appDeps {
	t.Helper()
	deps := routerDeps(t, config.NodeConfig{})
	deps.db = dbtest.NewIsolatedDB(t)
	store, err := auth.New(deps.db)
	if err != nil {
		t.Fatal(err)
	}
	deps.authStore = store
	deps.tokenMgr = auth.NewTokenManager([]byte("test-secret-key-32-bytes-long!!"), time.Minute)
	deps.cfg.Auth.Enabled = true
	return deps
}

func pubServe(t *testing.T, r http.Handler, method, path, token string) int {
	t.Helper()
	w := httptest.NewRecorder()
	req := httptest.NewRequest(method, path, nil)
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	r.ServeHTTP(w, req)
	return w.Code
}

func sign(t *testing.T, sign func(*auth.User) (string, time.Time, error), id int, role auth.Role) string {
	t.Helper()
	tok, _, err := sign(&auth.User{ID: id, Username: "u", Role: role})
	if err != nil {
		t.Fatal(err)
	}
	return tok
}

// Without the flag nothing is mounted; with it, user routes need a real
// (non-device) user and the registry needs an admin.
func TestPublicationRoutesFollowTheFlag(t *testing.T) {
	gin.SetMode(gin.TestMode)
	deps := authedDeps(t)
	user := sign(t, deps.tokenMgr.SignAccess, 5, auth.RoleUser)
	if code := pubServe(t, setupRouter(deps), http.MethodGet, "/api/publication/destinations", user); code != http.StatusNotFound {
		t.Fatalf("flag off: %d, want 404", code)
	}

	deps.cfg.Publication = publicationCfg(t)
	pub, err := newPublication(deps.cfg, deps.db, publicationHost{dataDir: t.TempDir(), peerPort: 42069, torrents: &fakeTorrents{}})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(pub.close)
	deps.publication = pub
	r := setupRouter(deps)

	admin := sign(t, deps.tokenMgr.SignAccess, 1, auth.RoleAdmin)
	device := sign(t, deps.tokenMgr.SignDeviceAccess, 5, auth.RoleUser)
	media := sign(t, deps.tokenMgr.SignMedia, 5, auth.RoleUser)
	deviceMedia := sign(t, deps.tokenMgr.SignDeviceMedia, 5, auth.RoleUser)
	const file, google = "/api/publication/intents/none/file", "/api/publication/intents/none/google"
	for _, tc := range []struct {
		method, path, token string
		want                int
	}{
		// A browser download carries the media token in its address.
		{http.MethodGet, file + "?token=" + media, "", http.StatusNotFound},
		{http.MethodGet, file + "?token=" + deviceMedia, "", http.StatusUnauthorized},
		{http.MethodGet, file, device, http.StatusUnauthorized},
		{http.MethodGet, file, "", http.StatusUnauthorized},
		{http.MethodGet, google, user, http.StatusNotFound},
		{http.MethodGet, google + "?token=" + media, "", http.StatusUnauthorized},
		{http.MethodGet, google, device, http.StatusUnauthorized},
		{http.MethodGet, "/api/publication/destinations", user, http.StatusOK},
		{http.MethodGet, "/api/publication/intents", user, http.StatusOK},
		{http.MethodGet, "/api/publication/intents", device, http.StatusUnauthorized},
		{http.MethodGet, "/api/publication/intents", "", http.StatusUnauthorized},
		{http.MethodGet, "/api/publication/drive/destinations", user, http.StatusForbidden},
		{http.MethodGet, "/api/publication/drive/destinations", admin, http.StatusOK},
	} {
		if code := pubServe(t, r, tc.method, tc.path, tc.token); code != tc.want {
			t.Fatalf("%s %s: %d, want %d", tc.method, tc.path, code, tc.want)
		}
	}
}

// The composed pipeline is never mounted without auth, even if handed one.
func TestPublicationRoutesNeedAuth(t *testing.T) {
	gin.SetMode(gin.TestMode)
	deps := authedDeps(t)
	deps.cfg.Publication = publicationCfg(t)
	pub, err := newPublication(deps.cfg, deps.db, publicationHost{dataDir: t.TempDir(), peerPort: 42069, torrents: &fakeTorrents{}})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(pub.close)
	deps.publication = pub
	deps.tokenMgr = nil
	if code := pubServe(t, setupRouter(deps), http.MethodGet, "/api/publication/drive/destinations", ""); code != http.StatusNotFound {
		t.Fatalf("auth off: %d, want 404", code)
	}
}

// start holds the node lease while it runs; close releases it.
func TestPublicationSupervisorHoldsTheNodeUntilClosed(t *testing.T) {
	db := dbtest.NewIsolatedDB(t)
	cfg := &config.Config{Publication: publicationCfg(t)}
	cfg.Auth.Enabled = true
	pub, err := newPublication(cfg, db, publicationHost{dataDir: t.TempDir(), peerPort: 42069, torrents: &fakeTorrents{}})
	if err != nil {
		t.Fatal(err)
	}
	pub.start()
	nodes, err := nodelease.New(db)
	if err != nil {
		t.Fatal(err)
	}
	// Watch the lease row without competing for it.
	deadline := time.Now().Add(10 * time.Second)
	for {
		var live bool
		err := db.QueryRow(`SELECT EXISTS (SELECT 1 FROM node_instances WHERE node_id = $1 AND lease_expires_at > now())`, "node-pubwire").Scan(&live)
		if err != nil {
			t.Fatal(err)
		}
		if live {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("the supervisor never took the node")
		}
		time.Sleep(50 * time.Millisecond)
	}
	if _, err := nodes.Acquire(context.Background(), "node-pubwire", nodelease.MinTTL); err == nil {
		t.Fatal("the node was free while the supervisor ran")
	}
	pub.close()
	if _, err := nodes.Acquire(context.Background(), "node-pubwire", nodelease.MinTTL); err != nil {
		t.Fatalf("node still held after close: %v", err)
	}
}

func TestNewPublicationRefusesADisabledOrInvalidConfig(t *testing.T) {
	db := dbtest.NewIsolatedDB(t)
	cfg := &config.Config{}
	if _, err := newPublication(cfg, db, publicationHost{dataDir: t.TempDir(), peerPort: 42069, torrents: &fakeTorrents{}}); err == nil {
		t.Fatal("built a pipeline with the flag off")
	}
	cfg.Publication = publicationCfg(t)
	if _, err := newPublication(cfg, db, publicationHost{dataDir: t.TempDir(), peerPort: 42069, torrents: &fakeTorrents{}}); err == nil {
		t.Fatal("built a pipeline with auth off")
	}
}

// A supervisor that stops on an error is started again, not left dead
// while the routes keep accepting intents.
func TestPublicationRestartsAStoppedSupervisor(t *testing.T) {
	db := dbtest.NewIsolatedDB(t)
	cfg := &config.Config{Publication: publicationCfg(t)}
	cfg.Auth.Enabled = true
	pub, err := newPublication(cfg, db, publicationHost{dataDir: t.TempDir(), peerPort: 42069, torrents: &fakeTorrents{}})
	if err != nil {
		t.Fatal(err)
	}
	var builds atomic.Int32
	real := pub.sup.NewExecutor
	pub.sup.NewExecutor = func(l nodelease.Lease) (publicationworker.Executor, error) {
		if builds.Add(1) == 1 {
			return nil, errors.New("first build fails")
		}
		return real(l)
	}
	pub.restartWait = 10 * time.Millisecond
	pub.start()
	defer pub.close()
	deadline := time.Now().Add(10 * time.Second)
	for builds.Load() < 2 {
		if time.Now().After(deadline) {
			t.Fatal("the supervisor was not restarted after it stopped")
		}
		time.Sleep(20 * time.Millisecond)
	}
}
