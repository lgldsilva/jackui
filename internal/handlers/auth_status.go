package handlers

import (
	"context"
	"log/slog"
	"net/http"

	"github.com/gin-gonic/gin"
	"github.com/lgldsilva/jackui/internal/auth"
	"github.com/lgldsilva/jackui/internal/handlers/httpshared"
)

func rejectInactiveAccount(ctx context.Context, c *gin.Context, store *auth.Store, user *auth.User) bool {
	if user.Active() {
		return false
	}
	_ = store.RevokeAllSessions(ctx, user.ID)
	respondInactiveAccount(ctx, c, user.Status)
	return true
}

func respondInactiveAccount(ctx context.Context, c *gin.Context, status auth.Status) {
	if status != auth.StatusPending && status != auth.StatusDisabled {
		slog.WarnContext(ctx, "auth: refusing unknown account status")
		status = auth.StatusDisabled
	}
	httpshared.RespondErrorMessageFields(c, http.StatusForbidden, "account inactive", gin.H{"status": string(status)})
}
