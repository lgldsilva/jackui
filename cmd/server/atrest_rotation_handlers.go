package main

import (
	"context"
	"errors"
	"net/http"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/anacrolix/torrent/metainfo"
	"github.com/gin-gonic/gin"

	"github.com/lgldsilva/jackui/internal/auth"
	"github.com/lgldsilva/jackui/internal/downloads"
	"github.com/lgldsilva/jackui/internal/handlers/httpshared"
	"github.com/lgldsilva/jackui/internal/streamer"
	"github.com/lgldsilva/jackui/internal/vault"
)

// rotationBusy reports whether a torrent still uses the mount rooted at root:
// a row downloading or moving there, or any non-archived row there whose
// torrent the streamer holds (seeding included). Their adapters cache the
// old key and the old protected names.
func rotationBusy(dls *downloads.Store, s *streamer.Streamer) func(ctx context.Context, root string) (bool, error) {
	return func(ctx context.Context, root string) (bool, error) {
		if dls == nil {
			return false, nil
		}
		rows, err := dls.ListAll(ctx)
		if err != nil {
			return false, err
		}
		for _, d := range rows {
			if d.ArchivedAt == nil && underRoot(root, d.FilePath, d.DestBase) && torrentInUse(d, s) {
				return true, nil
			}
		}
		return false, nil
	}
}

// torrentInUse: a transfer in flight, or a torrent the streamer holds.
func torrentInUse(d downloads.Download, s *streamer.Streamer) bool {
	if d.Status == downloads.StatusDownloading || d.Status == downloads.StatusMoving {
		return true
	}
	if s == nil {
		return false
	}
	var h metainfo.Hash
	if err := h.FromHexString(d.InfoHash); err != nil {
		return false
	}
	return s.IsActive(h)
}

// underRoot reports whether any of paths is root or lies inside it.
func underRoot(root string, paths ...string) bool {
	clean := filepath.Clean(root)
	for _, p := range paths {
		if p == "" {
			continue
		}
		p = filepath.Clean(p)
		if p == clean || strings.HasPrefix(p, clean+string(filepath.Separator)) {
			return true
		}
	}
	return false
}

// rotationStart is POST /api/enc/rotate {mount} → 202 {jobId}.
func rotationStart(r *rotationRunner) gin.HandlerFunc {
	return func(c *gin.Context) {
		var req struct {
			Mount string `json:"mount"`
		}
		if err := c.ShouldBindJSON(&req); err != nil || req.Mount == "" {
			httpshared.RespondErrorMessage(c, http.StatusBadRequest, "mount is required")
			return
		}
		job, err := r.Start(c.Request.Context(), req.Mount, actorOf(c))
		if err != nil {
			respondRotationError(c, err)
			return
		}
		c.JSON(http.StatusAccepted, gin.H{"jobId": job.ID, "job": job})
	}
}

// rotationJob is GET /api/enc/jobs/:id.
func rotationJob(r *rotationRunner) gin.HandlerFunc {
	return func(c *gin.Context) {
		job, err := r.Job(c.Request.Context(), c.Param("id"))
		if err != nil {
			respondRotationError(c, err)
			return
		}
		c.JSON(http.StatusOK, job)
	}
}

// rotationControl is POST /api/enc/jobs/:id/pause and /resume.
func rotationControl(r *rotationRunner, resume bool) gin.HandlerFunc {
	return func(c *gin.Context) {
		ctx := c.Request.Context()
		if _, err := r.Job(ctx, c.Param("id")); err != nil {
			respondRotationError(c, err)
			return
		}
		op := r.Pause
		if resume {
			op = r.Resume
		}
		job, err := op(ctx, c.Param("id"), actorOf(c))
		if err != nil {
			respondRotationError(c, err)
			return
		}
		c.JSON(http.StatusOK, job)
	}
}

// encAudit is GET /api/enc/audit?mount=&limit= (admin): the at-rest trail.
func encAudit(store *vault.Store) gin.HandlerFunc {
	return func(c *gin.Context) {
		limit, _ := strconv.Atoi(c.DefaultQuery("limit", "100"))
		events, err := store.AuditTrail(c.Request.Context(), c.Query("mount"), limit)
		if err != nil {
			httpshared.RespondError(c, http.StatusInternalServerError, err)
			return
		}
		c.JSON(http.StatusOK, events)
	}
}

// respondRotationError maps runner/store errors to the contract statuses.
func respondRotationError(c *gin.Context, err error) {
	switch {
	case errors.Is(err, vault.ErrJobNotFound):
		httpshared.RespondErrorMessage(c, http.StatusNotFound, "job not found")
	case errors.Is(err, vault.ErrJobActive), errors.Is(err, vault.ErrJobState),
		errors.Is(err, vault.ErrOtherJobActive),
		errors.Is(err, ErrRotationMountBusy), errors.Is(err, ErrRotationMigrating):
		httpshared.RespondErrorMessage(c, http.StatusConflict, err.Error())
	case errors.Is(err, vault.ErrScopeMissing):
		httpshared.RespondErrorMessage(c, http.StatusNotFound, "mount has no encrypted data yet")
	case strings.Contains(err.Error(), "not configured as encrypted"):
		httpshared.RespondErrorMessage(c, http.StatusBadRequest, err.Error())
	default:
		httpshared.RespondError(c, http.StatusInternalServerError, err)
	}
}

func actorOf(c *gin.Context) int64 {
	id, _, _ := auth.UserIDFromCtx(c)
	return int64(id)
}

// recoverRotations runs at boot: unfinished rotations fence their mounts and
// running ones resume on this instance (when it wins the lease).
func recoverRotations(r *rotationRunner) {
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	if err := r.Recover(ctx); err != nil {
		// Fail closed is not possible here without the job list; log loudly.
		logRotationRecover(err)
	}
}

// wireRotation builds the rotation runner, wires its guards and recovers the
// rotations a previous process left unfinished (before any route serves).
func wireRotation(deps *appDeps, resolver *atrestStorageResolver, dls *downloads.Store) *rotationRunner {
	r := newRotationRunner(deps.vaultStore, resolver)
	r.busy = rotationBusy(dls, deps.streamSrv)
	migration := deps.atRestMigration
	r.migrating = func(mount string) bool {
		return migration != nil && migration.Running(mount)
	}
	recoverRotations(r)
	ctx, stop := context.WithCancel(context.Background())
	go r.sweepLoop(ctx, rotationSweepEvery)
	deps.addCleanup(stop)
	return r
}
