package handlers

import (
	"fmt"
	"net/http"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/lgldsilva/jackui/internal/auth"
	"github.com/lgldsilva/jackui/internal/events"
)

const sseHeartbeatInterval = 25 * time.Second

// EventsStream handles GET /api/events — multiplexed SSE stream pushing
// lightweight invalidation signals (transfers, downloads, notifications) so
// browser tabs can relax idle polling without missing server-side updates.
func EventsStream(hub *events.Hub) gin.HandlerFunc {
	return func(c *gin.Context) {
		if hub == nil {
			c.Status(http.StatusServiceUnavailable)
			return
		}
		userID, isAdmin, _ := auth.UserIDFromCtx(c)
		if isAdmin {
			userID = 0
		}

		c.Header("Content-Type", "text/event-stream")
		c.Header("Cache-Control", "no-cache")
		c.Header("Connection", "keep-alive")
		c.Header("X-Accel-Buffering", "no")
		c.Status(http.StatusOK)

		ch, unsub := hub.Subscribe(userID)
		defer unsub()

		_, _ = fmt.Fprint(c.Writer, ": connected\n\n")
		c.Writer.Flush()

		ticker := time.NewTicker(sseHeartbeatInterval)
		defer ticker.Stop()

		ctx := c.Request.Context()
		for {
			select {
			case <-ctx.Done():
				return
			case ev, ok := <-ch:
				if !ok {
					return
				}
				_, _ = fmt.Fprintf(c.Writer, "event: %s\ndata: %s\n\n", ev.Name, ev.Data)
				c.Writer.Flush()
			case <-ticker.C:
				_, _ = fmt.Fprint(c.Writer, ": ping\n\n")
				c.Writer.Flush()
			}
		}
	}
}
