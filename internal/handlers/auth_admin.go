package handlers

import (
	"bytes"
	"errors"
	"fmt"
	"net/http"
	"os"
	"strconv"
	"strings"

	"github.com/gin-gonic/gin"
	"github.com/lgldsilva/jackui/internal/auth"
	"github.com/lgldsilva/jackui/internal/config"
	"github.com/lgldsilva/jackui/internal/handlers/httpshared"
	"github.com/lgldsilva/jackui/internal/httpretry"
)

type createUserReq struct {
	Username string    `json:"username"`
	Password string    `json:"password"`
	Role     auth.Role `json:"role"`
}

// SetUserStatus handles PATCH /api/auth/users/:id/status (admin only) — approve
// (active), disable, or re-enable an account.
func SetUserStatus(store *auth.Store) gin.HandlerFunc {
	return func(c *gin.Context) {
		id, err := strconv.Atoi(c.Param("id"))
		if err != nil {
			httpshared.RespondErrorMessage(c, http.StatusBadRequest, ErrInvalidID)
			return
		}
		var req struct {
			Status auth.Status `json:"status"`
		}
		if err := c.ShouldBindJSON(&req); err != nil {
			httpshared.RespondErrorMessage(c, http.StatusBadRequest, "status required")
			return
		}
		if req.Status != auth.StatusActive && req.Status != auth.StatusPending && req.Status != auth.StatusDisabled {
			httpshared.RespondErrorMessage(c, http.StatusBadRequest, "invalid status")
			return
		}
		claims, _ := auth.ClaimsFromCtx(c)
		if claims != nil && claims.UserID == id && req.Status != auth.StatusActive {
			httpshared.RespondErrorMessage(c, http.StatusBadRequest, "cannot disable yourself")
			return
		}
		// SetStatus + session revocation are one block action: detached so a
		// dropped admin connection cannot disable an account but leave its
		// refresh sessions alive.
		ctx, cancel := httpshared.DetachedCtx(c.Request.Context())
		defer cancel()
		if err := store.SetStatus(ctx, id, req.Status); err != nil {
			respondAdminChangeError(c, err)
			return
		}
		// Disabling kills active sessions so the block takes effect within one
		// access-token TTL instead of waiting for the refresh token to expire.
		if req.Status == auth.StatusDisabled {
			_ = store.RevokeAllSessions(ctx, id)
		}
		c.JSON(http.StatusOK, gin.H{"message": "status updated"})
	}
}

// CreateUser handles POST /api/auth/users (admin only).
func CreateUser(store *auth.Store) gin.HandlerFunc {
	return func(c *gin.Context) {
		var req createUserReq
		if err := c.ShouldBindJSON(&req); err != nil || req.Username == "" || req.Password == "" {
			httpshared.RespondErrorMessage(c, http.StatusBadRequest, "username + password required")
			return
		}
		id, err := store.CreateUser(c.Request.Context(), req.Username, req.Password, req.Role)
		if auth.IsTaken(err) {
			httpshared.RespondErrorMessage(c, http.StatusConflict, "username already in use")
			return
		}
		if err != nil {
			httpshared.RespondError(c, http.StatusInternalServerError, err)
			return
		}
		c.JSON(http.StatusOK, gin.H{"id": id})
	}
}

// ListUsers handles GET /api/auth/users (admin only).
func ListUsers(store *auth.Store) gin.HandlerFunc {
	return func(c *gin.Context) {
		users, err := store.ListUsers(c.Request.Context())
		if err != nil {
			httpshared.RespondError(c, http.StatusInternalServerError, err)
			return
		}
		if users == nil {
			users = []auth.User{}
		}
		c.JSON(http.StatusOK, users)
	}
}

// SetNtfyTopic handles POST /api/user/ntfy-topic — updates the logged-in
// user's ntfy.sh notification topic. Body: { topic: string }.
func SetNtfyTopic(store *auth.Store) gin.HandlerFunc {
	return func(c *gin.Context) {
		var req struct {
			Topic string `json:"topic"`
		}
		if err := c.ShouldBindJSON(&req); err != nil {
			httpshared.RespondErrorMessage(c, http.StatusBadRequest, "topic required")
			return
		}
		claims, _ := auth.ClaimsFromCtx(c)
		if err := store.SetNtfyTopic(c.Request.Context(), claims.UserID, req.Topic); err != nil {
			httpshared.RespondError(c, http.StatusInternalServerError, err)
			return
		}
		c.JSON(http.StatusOK, gin.H{"message": "topic updated"})
	}
}

// NotifyTest handles POST /api/user/notify-test — sends a test push
// notification to the user's ntfy topic (or the global default). Useful for
// verifying that ntfy is configured correctly from the Settings UI.
func NotifyTest(cfg *config.Config, store *auth.Store) gin.HandlerFunc {
	return func(c *gin.Context) {
		baseURL := ntfyBaseURL(cfg)
		topic := resolveNtfyTopic(cfg, store, c)
		if topic == "" {
			httpshared.RespondErrorMessage(c, http.StatusBadRequest, "no ntfy topic configured")
			return
		}
		if !postNtfyNotification(c, baseURL, topic) {
			return
		}
		c.JSON(http.StatusOK, gin.H{"message": "test notification sent"})
	}
}

func ntfyBaseURL(cfg *config.Config) string {
	if cfg.Notifications.NtfyBaseURL != "" {
		return cfg.Notifications.NtfyBaseURL
	}
	return "https://ntfy.sh"
}

func resolveNtfyTopic(cfg *config.Config, store *auth.Store, c *gin.Context) string {
	topic := cfg.Notifications.NtfyDefaultTopic
	if store == nil {
		return topic
	}
	claims, ok := auth.ClaimsFromCtx(c)
	if !ok {
		return topic
	}
	user, err := store.GetUserByID(c.Request.Context(), claims.UserID)
	if err != nil || user.NtfyTopic == "" {
		return topic
	}
	return user.NtfyTopic
}

func postNtfyNotification(c *gin.Context, baseURL, topic string) bool {
	url := fmt.Sprintf("%s/%s", strings.TrimRight(baseURL, "/"), topic)
	host, _ := os.Hostname()
	body := fmt.Sprintf("JackUI test notification (%s)", host)
	req, err := http.NewRequestWithContext(c.Request.Context(), "POST", url, bytes.NewBufferString(body))
	if err != nil {
		httpshared.RespondError(c, http.StatusInternalServerError, httpretry.RedactURL(err))
		return false
	}
	req.Header.Set("Title", "JackUI — Notification Test")
	req.Header.Set("Tags", "test,rocket")
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		httpshared.RespondError(c, http.StatusBadGateway, httpretry.RedactURL(err)) // the path holds the topic
		return false
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode >= 300 {
		httpshared.RespondErrorMessage(c, http.StatusBadGateway, fmt.Sprintf("ntfy returned %d", resp.StatusCode))
		return false
	}
	return true
}

func respondAdminChangeError(c *gin.Context, err error) {
	if errors.Is(err, auth.ErrLastAdmin) {
		httpshared.RespondErrorMessage(c, http.StatusConflict, auth.ErrLastAdmin.Error())
		return
	}
	httpshared.RespondError(c, http.StatusInternalServerError, err)
}

// DeleteUser handles DELETE /api/auth/users/:id (admin only). after runs once
// the user and everything they own is gone.
func DeleteUser(store *auth.Store, after ...func()) gin.HandlerFunc {
	return func(c *gin.Context) {
		id, err := strconv.Atoi(c.Param("id"))
		if err != nil {
			httpshared.RespondErrorMessage(c, http.StatusBadRequest, ErrInvalidID)
			return
		}
		claims, _ := auth.ClaimsFromCtx(c)
		if claims != nil && claims.UserID == id {
			httpshared.RespondErrorMessage(c, http.StatusBadRequest, "cannot delete yourself")
			return
		}
		if err := store.DeleteUser(c.Request.Context(), id); err != nil {
			respondAdminChangeError(c, err)
			return
		}
		for _, f := range after {
			f()
		}
		c.JSON(http.StatusOK, gin.H{"message": "deleted"})
	}
}
