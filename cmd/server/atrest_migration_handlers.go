package main

import (
	"errors"
	"net/http"

	"github.com/gin-gonic/gin"

	"github.com/lgldsilva/jackui/internal/handlers/httpshared"
)

// atRestMigrationStart is POST /api/enc/migration {mount}: it starts (or
// resumes) the admin-triggered migration of a plaintext library.
func atRestMigrationStart(r *migrationRunner) gin.HandlerFunc {
	return func(c *gin.Context) {
		var req struct {
			Mount string `json:"mount"`
		}
		if err := c.ShouldBindJSON(&req); err != nil || req.Mount == "" {
			httpshared.RespondErrorMessage(c, http.StatusBadRequest, "mount is required")
			return
		}
		status, err := r.Start(req.Mount)
		if err != nil {
			code := http.StatusInternalServerError
			switch {
			case errors.Is(err, ErrMigrationMount):
				code = http.StatusBadRequest
			case errors.Is(err, ErrMigrationBusy):
				code = http.StatusConflict
			}
			httpshared.RespondErrorMessage(c, code, err.Error())
			return
		}
		c.JSON(http.StatusAccepted, status)
	}
}

// atRestMigrationStatus is GET /api/enc/migration?mount=: the mount's job, or
// every configured encrypted mount when the query is empty.
func atRestMigrationStatus(r *migrationRunner) gin.HandlerFunc {
	return func(c *gin.Context) {
		if mount := c.Query("mount"); mount != "" {
			c.JSON(http.StatusOK, r.Snapshot(mount))
			return
		}
		c.JSON(http.StatusOK, r.All())
	}
}

// atRestMigrationPause is POST /api/enc/migration/pause {mount}: it cancels the
// running job; the sources already migrated stay migrated and Start resumes.
func atRestMigrationPause(r *migrationRunner) gin.HandlerFunc {
	return func(c *gin.Context) {
		var req struct {
			Mount string `json:"mount"`
		}
		if err := c.ShouldBindJSON(&req); err != nil || req.Mount == "" {
			httpshared.RespondErrorMessage(c, http.StatusBadRequest, "mount is required")
			return
		}
		c.JSON(http.StatusOK, func() migrationStatus {
			st, _ := r.Pause(req.Mount)
			return st
		}())
	}
}
