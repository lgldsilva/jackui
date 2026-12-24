package main

import (
	"context"
	"database/sql"
	"log"
	"net/url"
	"os"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/lgldsilva/jackui/internal/access"
	"github.com/lgldsilva/jackui/internal/auth"
	appdb "github.com/lgldsilva/jackui/internal/db"
	lh "github.com/lgldsilva/jackui/internal/handlers/local"
	"github.com/lgldsilva/jackui/internal/metrics"
)

// initDB opens the shared PostgreSQL pool and applies the unified schema. All
// stores receive this pool. Fatal if DATABASE_URL is unset or unreachable.
func initDB(deps *appDeps) {
	if deps.cfg.DatabaseURL == "" {
		log.Fatalf("DATABASE_URL missing — set JACKUI_DATABASE_URL (or DATABASE_URL / JACKUI_PG_*) with the PostgreSQL DSN")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 90*time.Second)
	defer cancel()
	pool, err := appdb.Open(ctx, deps.cfg.DatabaseURL, 60*time.Second)
	if err != nil {
		cancel()
		log.Fatalf("PostgreSQL init failed: %v", err)
	}
	deps.db = pool
	if err := metrics.RegisterDBStats(pool); err != nil {
		log.Printf("metrics: DB pool stats not exported: %v", err)
	}
	deps.addCleanup(func() { _ = pool.Close() })
	if deps.cfg.IsEdge() {
		initEdgeDB(ctx, deps, pool)
		return
	}
	if err := appdb.Migrate(pool); err != nil {
		cancel()
		log.Fatalf("PostgreSQL migrate failed: %v", err)
	}
	log.Printf("PostgreSQL pool ready; schema migrated")
}

// initEdgeDB: the edge never migrates (the primary owns the schema and the pool
// may sit on a read-only standby); it checks the schema and watches for the
// fallback to the standby so writes can be refused cleanly while degraded.
func initEdgeDB(ctx context.Context, deps *appDeps, pool *sql.DB) {
	if err := appdb.CheckSchema(ctx, pool); err != nil {
		log.Fatalf("PostgreSQL schema check failed: %v", err)
	}
	// Short lifetime so connections opened on the standby during an outage are
	// recycled back to the primary soon after it returns.
	pool.SetConnMaxLifetime(time.Minute)
	deps.dbProbe = appdb.NewReadOnlyProbe(pool)
	// Outlives the boot-time deadline of ctx, stopped at shutdown instead.
	probeCtx, stop := context.WithCancel(context.WithoutCancel(ctx))
	deps.addCleanup(stop)
	go deps.dbProbe.Run(probeCtx, 10*time.Second)
	log.Printf("PostgreSQL pool ready (edge: schema checked, not migrated)")
}

func initAuth(deps *appDeps) {
	deps.loginLockout = auth.NewLockout(5, 15*time.Minute)
	deps.deviceFlow = auth.NewDeviceFlow()
	// Wrong pairing codes per user: 10 misses → 15 min lock (codes can't be enumerated).
	deps.deviceLockout = auth.NewLockout(10, 15*time.Minute)
	if !deps.cfg.Auth.Enabled {
		if os.Getenv("JACKUI_ALLOW_INSECURE_AUTH") != "1" {
			log.Fatalf("Auth disabled — set JACKUI_AUTH_ENABLED=1 (recommended) or JACKUI_ALLOW_INSECURE_AUTH=1 for dev/LAN only")
		}
		log.Printf("WARNING: auth disabled with JACKUI_ALLOW_INSECURE_AUTH=1 — ALL endpoints are public, including admin routes (config, mounts, cache) and the Transmission RPC. Only run like this behind a trusted reverse proxy / on a private LAN.")
		return
	}
	initAuthStore(deps)
	initJWTSecret(deps)
	initPasskeys(deps)
	bootstrapAdmin(deps)
	if deps.cfg.IsEdge() {
		return // expired-token cleanup runs on the primary
	}
	go func() {
		for {
			time.Sleep(1 * time.Hour)
			_ = deps.authStore.CleanupExpired(context.Background())
		}
	}()
}

func initAuthStore(deps *appDeps) {
	authStore, err := auth.New(deps.db)
	if err != nil {
		log.Fatalf("Auth store init failed: %v", err)
	}
	deps.authStore = authStore
	// The access policy shares the pool; it enforces nothing until an admin
	// activates the reviewed preview (access_policy.active).
	deps.access = access.New(deps.db, deps.localBrowser)
	if deps.cfg.IsEdge() { // initEdgeLibraries narrows it when this node has mounts
		deps.access.RelayLocal = func(*gin.Context) bool { return true }
	}
	deps.access.DownloadDir = deps.cfg.Stream.DownloadDir
	deps.access.RemoteFS = lh.DetectRemoteFS
	log.Printf("Auth enabled: user store on PostgreSQL")
}

func initJWTSecret(deps *appDeps) {
	secret := []byte(deps.cfg.Auth.JWTSecret)
	// Auth is enabled here (initJWTSecret only runs from initAuth). A missing/
	// short secret used to fall back to a random one per boot — which silently
	// invalidated every session on each restart (refresh tokens, MFA flows). Fail
	// fast and demand a persistent secret instead of degrading auth silently.
	if len(secret) < 32 {
		log.Fatalf("Auth: jwt_secret missing or too short (%d bytes) — set jwt_secret in the config or JACKUI_JWT_SECRET with at least 32 bytes; an ephemeral secret logs out every session on each restart", len(secret))
	}
	deps.tokenMgr = auth.NewTokenManager(secret, 15*time.Minute)
}

func initPasskeys(deps *appDeps) {
	if deps.cfg.BaseURL == "" {
		log.Printf("Passkeys (WebAuthn): disabled — set JACKUI_BASE_URL to the public https origin to enable")
		return
	}
	u, perr := url.Parse(deps.cfg.BaseURL)
	if perr != nil || u.Host == "" {
		log.Printf("Passkeys (WebAuthn): disabled — set JACKUI_BASE_URL to the public https origin to enable")
		return
	}
	origin := u.Scheme + "://" + u.Host
	wm, werr := auth.NewWAManager(u.Hostname(), "JackUI", origin)
	if werr != nil {
		log.Printf("Passkeys: disabled — %v", werr)
		return
	}
	deps.waManager = wm
	log.Printf("Passkeys (WebAuthn): enabled for %s (RPID=%s)", origin, u.Hostname())
}

func bootstrapAdmin(deps *appDeps) {
	adminUser := deps.cfg.Auth.AdminUsername
	if adminUser == "" {
		adminUser = "admin"
	}
	if deps.cfg.Auth.AdminPassword == "" {
		log.Fatalf("Auth enabled but JACKUI_ADMIN_PASSWORD / config admin_password not set")
	}
	if err := deps.authStore.Bootstrap(context.Background(), adminUser, deps.cfg.Auth.AdminPassword); err != nil {
		log.Fatalf("Auth bootstrap failed: %v", err)
	}
	log.Printf("Admin user=%s", adminUser)
}
