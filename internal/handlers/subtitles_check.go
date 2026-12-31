package handlers

import (
	"net/http"

	"github.com/gin-gonic/gin"
	"github.com/lgldsilva/jackui/internal/handlers/httpshared"
	"github.com/lgldsilva/jackui/internal/middleware"
	"github.com/lgldsilva/jackui/internal/subtitles"
)

func SubtitlesCheck(client *subtitles.Client) gin.HandlerFunc {
	var cache subtitles.CheckCache
	return func(c *gin.Context) {
		if middleware.IsIncognito(c) {
			c.JSON(http.StatusOK, subtitles.Verdict{Language: "unknown", Video: "unknown"})
			return
		}
		var request struct {
			subtitles.CheckTarget
			ID   string `json:"id"`
			Text string `json:"text"`
		}
		// Bound JSON escaping and metadata as well as the decoded dialogue.
		c.Request.Body = http.MaxBytesReader(c.Writer, c.Request.Body, 2*subtitles.MaxCheckBytes+16384)
		if c.ShouldBindJSON(&request) != nil || len(request.Text) > subtitles.MaxCheckBytes {
			httpshared.RespondErrorMessage(c, http.StatusBadRequest, "invalid subtitle check")
			return
		}
		text := []byte(request.Text)
		if request.ID != "" {
			text = client.CachedText(request.ID)
		}
		c.JSON(http.StatusOK, cache.Check(text, request.CheckTarget))
	}
}
