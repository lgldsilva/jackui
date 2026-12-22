package handlers

import (
	"net/http"
	"strings"

	"github.com/gin-gonic/gin"
	"github.com/lgldsilva/jackui/internal/auth"
	"github.com/lgldsilva/jackui/internal/downloads"
	"github.com/lgldsilva/jackui/internal/handlers/httpshared"
	"github.com/lgldsilva/jackui/internal/history"
	"github.com/lgldsilva/jackui/internal/middleware"
	"github.com/lgldsilva/jackui/internal/parser"
	"github.com/lgldsilva/jackui/internal/streamer"
)

// enrichedCached is a cached result enriched with parsed quality, playable
// heuristic, media kind, audio-language badges, and user-specific flags
// (favorited/downloaded). Origin query is preserved via embedded
// CachedResult.Query for UI badges.
//
// Orchestrator decision (cross-cutting lane, finding 1): rehydration does NOT
// apply dual_only/prefer_dual here. History and cache views show the full
// searched set WITH badges; filtering is a live-search concern only. This
// keeps rehydrated rows identical to what was persisted instead of silently
// hiding rows the live search showed.
type enrichedCached struct {
	history.CachedResult
	Quality      parser.Quality    `json:"quality"`
	AudioFlags   parser.AudioFlags `json:"audioFlags"`
	Playable     bool              `json:"playable"`
	MediaKind    parser.MediaKind  `json:"mediaKind"`
	IsFavorited  bool              `json:"isFavorited"`
	IsDownloaded bool              `json:"isDownloaded"`
}

func enrichCached(items []history.CachedResult, e *resultEnricher) []enrichedCached {
	out := make([]enrichedCached, len(items))
	for i, r := range items {
		q := parser.Parse(r.Title)
		row := enrichedCached{
			CachedResult: r,
			Quality:      q,
			AudioFlags:   parser.DetectAudioFlags(r.Title),
			Playable:     parser.IsPlayable(r.Title, r.CategoryID, r.MagnetURI, q.Resolution),
			MediaKind:    parser.DetectKind(r.Title, r.CategoryID),
		}
		if e != nil && r.InfoHash != "" {
			row.IsFavorited = e.favHashes[r.InfoHash]
			row.IsDownloaded = e.dlHashes[strings.ToLower(r.InfoHash)]
		}
		out[i] = row
	}
	return out
}

// GetHistory handles GET /api/history — recent search entries (filtered per-user; admin sees all).
// ?all=1 lets admin opt-in to global view; default is own data even for admin.
func GetHistory(store *history.Store) gin.HandlerFunc {
	return func(c *gin.Context) {
		userID, isAdmin, _ := auth.UserIDFromCtx(c)
		includeAll := isAdmin && queryBool(c, "all")
		entries, err := store.RecentEntries(c.Request.Context(), 100, userID, includeAll)
		if httpshared.AbortIfClientGone(c, err) {
			return
		}
		if err != nil {
			httpshared.RespondError(c, http.StatusInternalServerError, err)
			return
		}
		if entries == nil {
			entries = []history.Entry{}
		}
		c.JSON(http.StatusOK, entries)
	}
}

// GetHistoryResults handles GET /api/history/results?q= — returns cached results for a query.
func GetHistoryResults(store *history.Store, favs *streamer.FavoritesStore, dls *downloads.Store) gin.HandlerFunc {
	return func(c *gin.Context) {
		query := c.Query("q")
		if query == "" {
			httpshared.RespondErrorMessage(c, http.StatusBadRequest, ErrQueryRequired)
			return
		}

		userID, isAdmin, _ := auth.UserIDFromCtx(c)
		includeAll := isAdmin && queryBool(c, "all")
		results, err := store.Search(c.Request.Context(), query, userID, includeAll)
		if err != nil {
			httpshared.RespondError(c, http.StatusInternalServerError, err)
			return
		}
		e := buildEnricher(c.Request.Context(), favs, dls, userID, includeAll, middleware.IsRevealHidden(c))
		c.JSON(http.StatusOK, enrichCached(results, e))
	}
}

// SearchCache handles GET /api/history/cache?q=&limit= — FTS5 search across all cached results.
func SearchCache(store *history.Store, favs *streamer.FavoritesStore, dls *downloads.Store) gin.HandlerFunc {
	return func(c *gin.Context) {
		query := c.Query("q")
		if query == "" {
			httpshared.RespondErrorMessage(c, http.StatusBadRequest, ErrQueryRequired)
			return
		}
		limit := 200
		userID, isAdmin, _ := auth.UserIDFromCtx(c)
		includeAll := isAdmin && queryBool(c, "all")
		results, err := store.SearchAll(c.Request.Context(), query, limit, userID, includeAll)
		if err != nil {
			httpshared.RespondError(c, http.StatusInternalServerError, err)
			return
		}
		e := buildEnricher(c.Request.Context(), favs, dls, userID, includeAll, middleware.IsRevealHidden(c))
		c.JSON(http.StatusOK, enrichCached(results, e))
	}
}

// DeleteHistory handles DELETE /api/history — clears the user's results, or one query if ?q= is provided.
// Admins with ?all=1 wipe everyone's data.
func DeleteHistory(store *history.Store) gin.HandlerFunc {
	return func(c *gin.Context) {
		userID, isAdmin, _ := auth.UserIDFromCtx(c)
		includeAll := isAdmin && queryBool(c, "all")
		if q := c.Query("q"); q != "" {
			if err := store.DeleteQuery(c.Request.Context(), q, userID, includeAll); err != nil {
				httpshared.RespondError(c, http.StatusInternalServerError, err)
				return
			}
			c.JSON(http.StatusOK, gin.H{"message": "query cleared"})
			return
		}
		if err := store.DeleteAll(c.Request.Context(), userID, includeAll); err != nil {
			httpshared.RespondError(c, http.StatusInternalServerError, err)
			return
		}
		c.JSON(http.StatusOK, gin.H{"message": "history cleared"})
	}
}
