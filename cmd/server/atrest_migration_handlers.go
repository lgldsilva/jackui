package main

import (
	"errors"
	"net/http"

	"github.com/gin-gonic/gin"

	"github.com/lgldsilva/jackui/internal/handlers/httpshared"
	"github.com/lgldsilva/jackui/internal/vault"
)

// migrationErrorCode maps a runner error to an HTTP status.
func migrationErrorCode(err error) int {
	switch {
	case errors.Is(err, ErrMigrationMount):
		return http.StatusBadRequest
	case errors.Is(err, vault.ErrJobActive), errors.Is(err, vault.ErrOtherJobActive),
		errors.Is(err, ErrMountRotating):
		return http.StatusConflict
	}
	return http.StatusInternalServerError
}

// migrationMountBody reads {mount} from a POST body.
func migrationMountBody(c *gin.Context) (string, bool) {
	var req struct {
		Mount string `json:"mount"`
	}
	if err := c.ShouldBindJSON(&req); err != nil || req.Mount == "" {
		httpshared.RespondErrorMessage(c, http.StatusBadRequest, "mount is required")
		return "", false
	}
	return req.Mount, true
}

// atRestMigrationStart is POST /api/enc/migration {mount}: it starts (or
// resumes) the admin-triggered migration of a plaintext library.
func atRestMigrationStart(r *migrationRunner) gin.HandlerFunc {
	return func(c *gin.Context) {
		mount, ok := migrationMountBody(c)
		if !ok {
			return
		}
		status, err := r.Start(c.Request.Context(), mount)
		if err != nil {
			code := migrationErrorCode(err)
			msg := err.Error()
			if code == http.StatusInternalServerError {
				logMigration("[WARN] migration start %q: %s", httpshared.SanitizeForLog(mount), httpshared.SanitizeForLog(err.Error()))
				msg = "migration could not start"
			}
			httpshared.RespondErrorMessage(c, code, msg)
			return
		}
		c.JSON(http.StatusAccepted, status)
	}
}

// atRestMigrationStatus is GET /api/enc/migration?mount=[&legacy=1]: the
// mount's job (with the plaintext files left when legacy=1), or every
// configured encrypted mount when the query is empty.
func atRestMigrationStatus(r *migrationRunner) gin.HandlerFunc {
	return func(c *gin.Context) {
		ctx := c.Request.Context()
		mount := c.Query("mount")
		if mount == "" {
			all, err := r.All(ctx)
			if err != nil {
				httpshared.RespondErrorMessage(c, http.StatusInternalServerError, "migration status unavailable")
				return
			}
			c.JSON(http.StatusOK, all)
			return
		}
		st, err := r.Snapshot(ctx, mount)
		if err != nil {
			httpshared.RespondErrorMessage(c, http.StatusInternalServerError, "migration status unavailable")
			return
		}
		if c.Query("legacy") == "1" {
			files, bytes, err := r.LegacyCount(ctx, mount)
			if err != nil {
				code := migrationErrorCode(err)
				msg := "could not count the plaintext files"
				if code == http.StatusBadRequest {
					msg = err.Error()
				}
				httpshared.RespondErrorMessage(c, code, msg)
				return
			}
			st.LegacyFiles, st.LegacyBytes = &files, &bytes
		}
		c.JSON(http.StatusOK, st)
	}
}

// atRestMigrationPause is POST /api/enc/migration/pause {mount}: it stops the
// running job on whichever instance runs it; the files already migrated stay
// migrated and Start resumes.
func atRestMigrationPause(r *migrationRunner) gin.HandlerFunc {
	return func(c *gin.Context) {
		mount, ok := migrationMountBody(c)
		if !ok {
			return
		}
		st, err := r.Pause(c.Request.Context(), mount)
		if err != nil {
			httpshared.RespondErrorMessage(c, http.StatusInternalServerError, "migration pause failed")
			return
		}
		c.JSON(http.StatusOK, st)
	}
}
