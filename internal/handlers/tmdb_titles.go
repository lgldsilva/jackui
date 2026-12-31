package handlers

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/gin-gonic/gin"
	"github.com/lgldsilva/jackui/internal/auth"
	"github.com/lgldsilva/jackui/internal/handlers/chat"
	"github.com/lgldsilva/jackui/internal/handlers/httpshared"
	"github.com/lgldsilva/jackui/internal/tmdb"
)

// MaxTmdbTitlesBody bounds POST /api/tmdb/titles: a title, a year and a kind.
const MaxTmdbTitlesBody = 1 << 10

// titlesBudget bounds one catalog lookup, retries included.
const titlesBudget = 8 * time.Second

const errTitlesBody = "query must have 1 to 200 characters; year must be 0 or a 4-digit year; kind must be movie or tv"

type titlesRequest struct {
	Query string `json:"query"`
	Year  int    `json:"year"`
	Kind  string `json:"kind"`
}

// TmdbTitles — POST /api/tmdb/titles {query, year?, kind?}. Catalog candidates
// for a title as typed, best first (up to 5). POST keeps the title out of the
// URL, which the access log records. 200+list (possibly empty), 400 on a bad
// body, 413 over the body cap, 429 over the per-user budget, 503 (no key),
// 502 on upstream error.
func TmdbTitles(search func(context.Context, string, int, string) ([]tmdb.Match, error), l *chat.Limiter) gin.HandlerFunc {
	return func(ctx *gin.Context) {
		var req titlesRequest
		if status, msg := bindTitles(ctx, &req); status != 0 {
			httpshared.RespondErrorMessage(ctx, status, msg)
			return
		}
		release := admitCatalog(ctx, l)
		if release == nil {
			return
		}
		defer release()
		cctx, cancel := context.WithTimeout(ctx.Request.Context(), titlesBudget)
		defer cancel()
		found, err := search(cctx, strings.TrimSpace(req.Query), req.Year, req.Kind)
		if err != nil {
			respondCatalogError(ctx, err)
			return
		}
		ctx.JSON(http.StatusOK, found)
	}
}

// TmdbImdbID — GET /api/tmdb/titles/:kind/:id/imdb. The IMDb id of a catalog
// title, {imdbId: ""} when it has none; an upstream failure is 502, never an
// empty id. 400 on bad params, 429, 503 and 502 as above.
func TmdbImdbID(lookup func(context.Context, string, int) (string, error), l *chat.Limiter) gin.HandlerFunc {
	return func(ctx *gin.Context) {
		kind := ctx.Param("kind")
		id, err := strconv.ParseUint(ctx.Param("id"), 10, 31)
		if (kind != "movie" && kind != "tv") || err != nil || id == 0 {
			httpshared.RespondErrorMessage(ctx, http.StatusBadRequest, "kind (movie|tv) and a positive id are required")
			return
		}
		release := admitCatalog(ctx, l)
		if release == nil {
			return
		}
		defer release()
		cctx, cancel := context.WithTimeout(ctx.Request.Context(), titlesBudget)
		defer cancel()
		imdbID, err := lookup(cctx, kind, int(id))
		if err != nil {
			respondCatalogError(ctx, err)
			return
		}
		ctx.JSON(http.StatusOK, gin.H{"imdbId": imdbID})
	}
}

// bindTitles decodes and validates the body; status 0 means req is usable.
func bindTitles(ctx *gin.Context, req *titlesRequest) (int, string) {
	if ctx.Request.Body == nil {
		return http.StatusBadRequest, "invalid request body"
	}
	dec := json.NewDecoder(ctx.Request.Body)
	if err := dec.Decode(req); err != nil {
		return titlesDecodeError(err)
	}
	// Require EOF so trailing bytes past MaxTmdbTitlesBody still trigger 413.
	var trailing any
	if err := dec.Decode(&trailing); err != io.EOF {
		return titlesDecodeError(err)
	}
	if n := utf8.RuneCountInString(strings.TrimSpace(req.Query)); n < 1 || n > maxSeriesQuery ||
		req.Year < 0 || req.Year > 9999 || (req.Kind != "" && req.Kind != "movie" && req.Kind != "tv") {
		return http.StatusBadRequest, errTitlesBody
	}
	return 0, ""
}

func titlesDecodeError(err error) (int, string) {
	var tooBig *http.MaxBytesError
	if errors.As(err, &tooBig) {
		return http.StatusRequestEntityTooLarge, "request body too large"
	}
	return http.StatusBadRequest, "invalid request body"
}

// admitCatalog reserves one catalog slot for the caller; a nil release means
// the budget is spent and the 429 is already written.
func admitCatalog(ctx *gin.Context, l *chat.Limiter) func() {
	uid, _, _ := auth.UserIDFromCtx(ctx) // 0 for everyone when auth is off
	release, wait, ok := l.Acquire(uid)
	if !ok {
		chat.SetRetryAfter(ctx, wait)
		httpshared.RespondErrorMessage(ctx, http.StatusTooManyRequests, "TMDB rate limit exceeded")
		return nil
	}
	return release
}

// respondCatalogError answers a failed lookup without echoing the upstream.
func respondCatalogError(ctx *gin.Context, err error) {
	switch {
	case errors.Is(err, tmdb.ErrDisabled):
		httpshared.RespondErrorMessage(ctx, http.StatusServiceUnavailable, ErrTMDBDisabled)
	case httpshared.AbortIfClientGone(ctx, err):
	default:
		httpshared.RespondErrorMessage(ctx, http.StatusBadGateway, "TMDB unavailable")
	}
}
