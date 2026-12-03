package handlers

import (
	"context"
	"net/http"

	"github.com/gin-gonic/gin"
	"github.com/lgldsilva/jackui/internal/auth"
	"github.com/lgldsilva/jackui/internal/handlers/httpshared"
)

// rejectInactiveAccount is the shared inactive-account rule for refresh and
// media tokens: 403 "account inactive" plus the account's status, and every
// refresh session revoked so disabling an account takes effect immediately.
// The revocation is best-effort — on a read-only standby it silently no-ops
// and the 403 still goes out. Login, device-session and OAuth keep
// respondIfInactive (different body, no revocation) — pick by call site, they
// are not interchangeable.
//
// ctx is the caller's context, passed through to RevokeAllSessions on
// purpose: refresh and media-token callers pass their DetachedCtx so the
// revocation survives a client disconnect. Never substitute
// c.Request.Context() inside this helper.
func rejectInactiveAccount(ctx context.Context, c *gin.Context, store *auth.Store, user *auth.User) bool {
	if user.Status == auth.StatusActive || user.Status == "" {
		return false
	}
	_ = store.RevokeAllSessions(ctx, user.ID)
	httpshared.RespondErrorMessageFields(c, http.StatusForbidden, "account inactive", gin.H{"status": string(user.Status)})
	return true
}
