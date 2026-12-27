package handlers

import (
	"context"
	"errors"
	"net/http"
	"strings"
	"unicode/utf8"

	"github.com/gin-gonic/gin"
	"github.com/lgldsilva/jackui/internal/handlers/httpshared"
	"github.com/lgldsilva/jackui/internal/tmdb"
)

// maxSeriesQuery bounds, in characters, the name sent to TMDB.
const maxSeriesQuery = 200

// TmdbSearchSeries — GET /api/tmdb/search/tv?q=name. TV shows by name, best
// first. 200+list (possibly empty), 400 without a usable name, 503 (no key), or
// 502 on upstream error.
func TmdbSearchSeries(search func(context.Context, string) ([]tmdb.Match, error)) gin.HandlerFunc {
	return func(ctx *gin.Context) {
		name := strings.TrimSpace(ctx.Query("q"))
		if name == "" || utf8.RuneCountInString(name) > maxSeriesQuery {
			httpshared.RespondErrorMessage(ctx, http.StatusBadRequest, "q must have 1 to 200 characters")
			return
		}
		found, err := search(ctx.Request.Context(), name)
		switch {
		case errors.Is(err, tmdb.ErrDisabled):
			httpshared.RespondErrorMessage(ctx, http.StatusServiceUnavailable, ErrTMDBDisabled)
		case err != nil:
			httpshared.RespondErrorMessage(ctx, http.StatusBadGateway, "TMDB series search unavailable")
		default:
			ctx.JSON(http.StatusOK, found)
		}
	}
}
