package handlers

import (
	"net/http"
	"strings"

	"github.com/gin-gonic/gin"
	"github.com/lgldsilva/jackui/internal/auth"
	"github.com/lgldsilva/jackui/internal/handlers/httpshared"
	"github.com/lgldsilva/jackui/internal/transcode"
)

// PlaybackControl manages a logical player, never the underlying torrent.
// POST for all operations keeps media-only credentials out of the control plane.
func PlaybackControl(mgr *transcode.HLSSessionManager) gin.HandlerFunc {
	return func(c *gin.Context) {
		owner, id := auth.UserKey(c), httpshared.PlaybackSession(c)
		c.Header("Cache-Control", "private, no-store")
		if owner == "u0" {
			c.Status(http.StatusForbidden)
			return
		}
		if !strings.HasPrefix(id, "p1-") || len(id) < 35 {
			c.Status(http.StatusBadRequest)
			return
		}
		switch c.Query("action") {
		case "passive":
			if !mgr.RegisterPassivePlayback(owner, id) {
				c.Status(http.StatusConflict)
				return
			}
		case "start":
			if !mgr.RegisterPlayback(owner, id) {
				c.Status(http.StatusConflict)
				return
			}
		case "release":
			mgr.ReleasePlayback(owner, id)
			c.Status(http.StatusNoContent)
			return
		case "status":
		default:
			c.Status(http.StatusBadRequest)
			return
		}
		c.JSON(http.StatusOK, gin.H{"status": mgr.PlaybackStatus(owner, id), "mode": mgr.PlaybackMode(owner, id), "encoder": mgr.PlaybackEncoder(owner, id)})
	}
}
