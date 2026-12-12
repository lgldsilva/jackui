package handlers

import (
	"context"
	"errors"
	"log/slog"
	"net/http"
	"strconv"

	"github.com/gin-gonic/gin"

	"github.com/lgldsilva/jackui/internal/auth"
	"github.com/lgldsilva/jackui/internal/handlers/httpshared"
	"github.com/lgldsilva/jackui/internal/watchfolder/held"
)

// WatchHeld is the watch folder's held list (watchfolder.Ledger, package held): Drive
// drops under _paused/_review that wait for their owner.
type WatchHeld interface {
	HeldItems(ctx context.Context, owner int) ([]held.Item, error)
	Start(ctx context.Context, id int64, owner int) error
	Discard(ctx context.Context, id int64, owner int) error
}

// Routes (owner-scoped: an item is only ever the caller's own):
//
//	GET    /watch/held            the caller's held and starting items
//	POST   /watch/held/:id/start  publish it (the primary's scanner runs it)
//	DELETE /watch/held/:id        discard it (a later drop adds it again)

// WatchHeldList handles GET /api/watch/held.
func WatchHeldList(store WatchHeld) gin.HandlerFunc {
	return func(c *gin.Context) {
		user, _, ok := auth.UserIDFromCtx(c)
		if !ok {
			httpshared.RespondErrorMessage(c, http.StatusUnauthorized, "authentication required")
			return
		}
		items, err := store.HeldItems(c.Request.Context(), user)
		if err != nil {
			watchHeldFailed(c, err)
			return
		}
		c.JSON(http.StatusOK, gin.H{"items": items})
	}
}

// WatchHeldStart handles POST /api/watch/held/:id/start.
func WatchHeldStart(store WatchHeld) gin.HandlerFunc {
	return watchHeldAction(store.Start, http.StatusAccepted)
}

// WatchHeldDiscard handles DELETE /api/watch/held/:id.
func WatchHeldDiscard(store WatchHeld) gin.HandlerFunc {
	return watchHeldAction(store.Discard, http.StatusNoContent)
}

func watchHeldAction(act func(context.Context, int64, int) error, okStatus int) gin.HandlerFunc {
	return func(c *gin.Context) {
		user, _, ok := auth.UserIDFromCtx(c)
		if !ok {
			httpshared.RespondErrorMessage(c, http.StatusUnauthorized, "authentication required")
			return
		}
		id, err := strconv.ParseInt(c.Param("id"), 10, 64)
		if err != nil || id <= 0 {
			httpshared.RespondErrorMessage(c, http.StatusBadRequest, ErrInvalidID)
			return
		}
		if err := act(c.Request.Context(), id, user); err != nil {
			watchHeldFailed(c, err)
			return
		}
		c.Status(okStatus)
		c.Writer.WriteHeaderNow()
	}
}

func watchHeldFailed(c *gin.Context, err error) {
	if errors.Is(err, held.ErrNotFound) {
		httpshared.RespondErrorMessage(c, http.StatusNotFound, "held item not found")
		return
	}
	slog.ErrorContext(c.Request.Context(), "watch folder held list", "err", err)
	httpshared.RespondErrorMessage(c, http.StatusInternalServerError, "watch folder unavailable")
}
