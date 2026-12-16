package handlers

import (
	"fmt"
	"log"
	"net/http"

	"github.com/gin-gonic/gin"
	"github.com/lgldsilva/jackui/internal/auth"
	"github.com/lgldsilva/jackui/internal/handlers/httpshared"
	"github.com/lgldsilva/jackui/internal/metrics/events"
	"github.com/lgldsilva/jackui/internal/middleware"
)

// ClientLogPayload is the shape the browser sends.
// `data` is free-form — typically a video-diagnostic snapshot.
type ClientLogPayload struct {
	Level string         `json:"level" binding:"required"` // "info" | "warn" | "error"
	Tag   string         `json:"tag"`                      // e.g. "player"
	Msg   string         `json:"msg" binding:"required"`
	Data  map[string]any `json:"data"`
}

// ClientLog accepts diagnostic messages from the browser and writes them to the
// server log. Useful for debugging Safari-only HEVC/HLS path issues where the
// user can't easily share devtools output.
//
// Trade-off: this is an authenticated firehose — a malicious client could spam
// logs. Body size limited and structured to keep parse cost bounded.
func ClientLog() gin.HandlerFunc {
	return func(c *gin.Context) {
		// Reject anything obviously huge (>16KiB JSON is plenty for diagnostics).
		c.Request.Body = http.MaxBytesReader(c.Writer, c.Request.Body, 16*1024)

		var p ClientLogPayload
		if err := c.ShouldBindJSON(&p); err != nil {
			httpshared.RespondError(c, http.StatusBadRequest, err)
			return
		}
		if p.Tag == "playback-timing" {
			ms, ok := p.Data["ms"].(float64)
			transport, _ := p.Data["transport"].(string)
			if ok {
				events.ObservePlayback(p.Msg, transport, ms)
			}
			c.Status(http.StatusNoContent)
			return
		}
		userID, _, _ := auth.UserIDFromCtx(c)
		tag := p.Tag
		if tag == "" {
			tag = "client"
		}
		// Use the standard log package — appears in `docker logs jackui`
		// alongside Gin's request log. Single-line so it's grep-friendly.
		// The player reports stream URLs (src/currentSrc) that carry ?token=<JWT>
		// — logging them verbatim would defeat the whole reason ?token= is
		// restricted to media paths (keeping credentials out of logs).
		line := fmt.Sprintf("[%s] user=%d level=%s msg=%q data=%v", tag, userID, p.Level, p.Msg, p.Data)
		log.Print(middleware.RedactToken(line))
		c.Status(http.StatusNoContent)
	}
}
