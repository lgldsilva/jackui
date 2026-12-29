package handlers

import (
	"net/http"

	"github.com/gin-gonic/gin"
	"github.com/lgldsilva/jackui/internal/auth"
	"github.com/lgldsilva/jackui/internal/downloads"
	"github.com/lgldsilva/jackui/internal/local"
	"github.com/lgldsilva/jackui/internal/middleware"
	"github.com/lgldsilva/jackui/internal/seedgoal"
	"github.com/lgldsilva/jackui/internal/streamer"
)

func SeedGoals(w *seedgoal.Watch, s *streamer.Streamer, b *local.Browser, a *auth.Store) gin.HandlerFunc {
	return func(c *gin.Context) {
		id, _, ok := auth.UserIDFromCtx(c)
		if !ok || id <= 0 {
			c.AbortWithStatus(http.StatusUnauthorized)
			return
		}
		ctx := c.Request.Context()
		var filter hiddenDownloadFilter
		if !middleware.IsRevealHidden(c) {
			if s == nil || s.Favorites() == nil {
				c.AbortWithStatus(http.StatusServiceUnavailable)
				return
			}
			curtain, err := s.Favorites().HiddenFavorites(ctx, id, false)
			if err != nil {
				c.AbortWithStatus(http.StatusServiceUnavailable)
				return
			}
			filter = hiddenDownloadFilter{curtain: curtain, prefixes: hiddenLocalPrefixes(ctx, s, b, a, id, false)}
		}
		goals, err := w.List(ctx, int64(id), filter.hidesGoal)
		if err != nil {
			c.AbortWithStatus(http.StatusServiceUnavailable)
			return
		}
		c.Header("Cache-Control", "private, no-store")
		c.JSON(http.StatusOK, goals)
	}
}

func (h hiddenDownloadFilter) hidesGoal(hash string, rows []seedgoal.Source) bool {
	if h.empty() {
		return false
	}
	if h.curtain.Hashes[hash] {
		return true
	}
	known := false
	for _, r := range rows {
		if r.Gone {
			continue
		}
		if h.hides(downloads.Download{InfoHash: hash, Name: r.Name, FilePath: r.Path}) {
			return true
		}
		if r.Name == "" && len(h.curtain.Names) > 0 || !r.Drive && r.Path == "" && len(h.prefixes) > 0 {
			return true
		}
		known = true
	}
	return !known && (len(h.curtain.Names) > 0 || len(h.prefixes) > 0)
}
