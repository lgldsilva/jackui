package handlers

import (
	"context"
	"errors"
	"net/http"
	"strconv"

	"github.com/gin-gonic/gin"
	"github.com/lgldsilva/jackui/internal/handlers/httpshared"
	"github.com/lgldsilva/jackui/internal/tmdb"
)

// TmdbEpisodes lists released episodes for the series download preview.
func TmdbEpisodes(load func(context.Context, int) (*tmdb.Series, error)) gin.HandlerFunc {
	return func(ctx *gin.Context) {
		id, err := strconv.ParseUint(ctx.Param("id"), 10, 31)
		if err != nil || id == 0 {
			httpshared.RespondErrorMessage(ctx, http.StatusBadRequest, "positive TMDB series id required")
			return
		}
		series, err := load(ctx.Request.Context(), int(id))
		switch {
		case errors.Is(err, tmdb.ErrDisabled):
			httpshared.RespondErrorMessage(ctx, http.StatusServiceUnavailable, ErrTMDBDisabled)
		case err != nil:
			httpshared.RespondErrorMessage(ctx, http.StatusBadGateway, "TMDB series catalog unavailable")
		default:
			ctx.JSON(http.StatusOK, series)
		}
	}
}
