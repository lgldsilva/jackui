package handlers

import (
	"context"
	"errors"
	"log/slog"
	"net/http"
	"strconv"
	"sync"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/lgldsilva/jackui/internal/auth"
	"github.com/lgldsilva/jackui/internal/handlers/httpshared"
)

const (
	errTokenSigningFailed = "token signing failed"
	errNotAuthenticated   = "not authenticated"
)

// Concurrent tabs may both present the same cookie.
const refreshGrace = 30 * time.Second

type loginReq struct {
	Username string `json:"username"`
	Password string `json:"password"`
	Remember bool   `json:"remember"`
	Totp     string `json:"totp"` // 2nd factor when the account has MFA enabled
}

type tokenResp = auth.TokenPair

func sessionOptions(c *gin.Context, remember bool) auth.SessionOptions {
	return auth.SessionOptions{Remember: remember, UserAgent: c.Request.UserAgent(), IP: c.ClientIP()}
}

func Login(store *auth.Store, tm *auth.TokenManager, lockout *auth.Lockout) gin.HandlerFunc {
	return func(c *gin.Context) {
		var req loginReq
		if err := c.ShouldBindJSON(&req); err != nil {
			httpshared.RespondErrorMessage(c, http.StatusBadRequest, "username + password required")
			return
		}
		if respondIfLocked(c, lockout, req.Username) {
			return
		}
		// A disconnected client must still be charged for a bad guess.
		ctx, cancel := httpshared.DetachedCtx(c.Request.Context())
		defer cancel()
		user, err := store.VerifyPassword(ctx, req.Username, req.Password)
		if errors.Is(err, auth.ErrInvalidCredentials) {
			lockout.Fail(req.Username)
			httpshared.RespondError(c, http.StatusUnauthorized, auth.ErrInvalidCredentials)
			return
		}
		if err != nil {
			authUnavailable(c)
			return
		}
		if respondIfInactive(c, user.Status) {
			return
		}
		login := loginHandler{store, tm, lockout}
		login.finish(c, user, req)
	}
}

func authUnavailable(c *gin.Context) {
	httpshared.RespondErrorMessage(c, http.StatusServiceUnavailable, "authentication temporarily unavailable")
}

func accountForClaims(ctx context.Context, c *gin.Context, store *auth.Store, id int) *auth.User {
	user, err := store.GetUserByID(ctx, id)
	if errors.Is(err, auth.ErrUserNotFound) {
		httpshared.RespondError(c, http.StatusUnauthorized, auth.ErrUserNotFound)
		return nil
	}
	if err != nil {
		authUnavailable(c)
		return nil
	}
	return user
}

func respondIfLocked(c *gin.Context, lockout *auth.Lockout, username string) bool {
	locked, rem := lockout.Locked(username)
	if !locked {
		return false
	}
	c.Header("Retry-After", strconv.Itoa(int(rem.Seconds())+1))
	httpshared.RespondErrorMessage(c, http.StatusTooManyRequests, "too many attempts — retry in "+rem.Round(time.Second).String())
	return true
}

// respondIfInactive is the login/passkey/device-session/OAuth responder
// (refresh and media tokens revoke inactive sessions). It fails closed: only
// StatusActive (and the legacy empty status, see auth.StatusLegacyActive)
// passes; pending gets its own 403, anything else — disabled or an unknown
// status — the disabled 403.
func respondIfInactive(c *gin.Context, status auth.Status) bool {
	switch status {
	case auth.StatusActive, auth.StatusLegacyActive:
		return false
	case auth.StatusPending:
		httpshared.RespondErrorMessageFields(c, http.StatusForbidden, "account awaiting approval or email confirmation", gin.H{"status": "pending"})
		return true
	case auth.StatusDisabled: // same answer as an unknown status, without the warning
	default:
		// Fail closed: users.status has no CHECK constraint, so an unknown
		// value is refused like a disabled account — logged, never echoed.
		slog.WarnContext(c.Request.Context(), "auth: refusing unknown account status", "status", string(status))
	}
	httpshared.RespondErrorMessageFields(c, http.StatusForbidden, "account disabled", gin.H{"status": "disabled"})
	return true
}

type loginHandler struct {
	store   *auth.Store
	tm      *auth.TokenManager
	lockout *auth.Lockout
}

func (req loginReq) missingMFA(c *gin.Context, user *auth.User) bool {
	if !user.MfaEnabled || req.Totp != "" {
		return false
	}
	httpshared.RespondErrorMessageFields(c, http.StatusUnauthorized, "MFA code required", gin.H{"mfaRequired": true})
	return true
}

func (h loginHandler) finish(c *gin.Context, user *auth.User, req loginReq) bool {
	if req.missingMFA(c, user) {
		return false
	}
	ctx := c.Request.Context()
	checks, cancel := httpshared.DetachedCtx(ctx)
	defer cancel()
	login := auth.LoginSession{User: user, Code: req.Totp, SessionOptions: sessionOptions(c, req.Remember)}
	pair, err := h.store.IssueLoginTokens(ctx, checks, h.tm, login)
	if errors.Is(err, auth.ErrInvalidMFA) {
		h.lockout.Fail(user.Username)
		httpshared.RespondErrorMessageFields(c, http.StatusUnauthorized, "invalid MFA code", gin.H{"mfaRequired": true})
		return false
	}
	if err != nil {
		authUnavailable(c)
		return false
	}
	h.lockout.Reset(user.Username)
	writeTokens(c, pair, req.Remember)
	return true
}

func Refresh(store *auth.Store, tm *auth.TokenManager) gin.HandlerFunc {
	return func(c *gin.Context) {
		var body struct {
			Refresh string `json:"refresh"`
		}
		if err := c.ShouldBindJSON(&body); err != nil || body.Refresh == "" {
			body.Refresh = refreshFromCookie(c)
		}
		if body.Refresh == "" {
			httpshared.RespondErrorMessage(c, http.StatusBadRequest, "refresh token required")
			return
		}
		// Disconnecting must not cancel a replay revocation.
		ctx, cancel := httpshared.DetachedCtx(c.Request.Context())
		defer cancel()
		req := auth.RefreshRequest{Token: body.Refresh, Grace: refreshGrace, UserAgent: c.Request.UserAgent(), IP: c.ClientIP()}
		result, err := store.RotateRefreshToken(ctx, req, tm)
		if err != nil {
			authUnavailable(c)
			return
		}
		if result.Outcome == auth.RefreshInvalid || result.Outcome == auth.RefreshReuse {
			httpshared.RespondErrorMessage(c, http.StatusUnauthorized, "invalid refresh token")
			return
		}
		if !result.Pair.User.Active() {
			respondInactiveAccount(ctx, c, result.Pair.User.Status)
			return
		}
		writeTokens(c, result.Pair, result.Remember)
	}
}

// MediaToken handles POST /api/auth/media-token — emits a long-lived JWT
// (scope="media") for use as ?token= in <video>/<track>/<img> URLs. The
// regular access token's 15min TTL causes the player to reset playback on
// refresh (the new query string makes <video> treat the src as a new media);
// the media token survives the entire playback session so the URL doesn't
// change mid-stream. Caller must be authenticated via Required middleware.
// Inactive accounts are refused exactly like refresh: 403 "account inactive"
// with the status, and every refresh session revoked.
func MediaToken(store *auth.Store, tm *auth.TokenManager) gin.HandlerFunc {
	return func(c *gin.Context) {
		// Detached, like refresh and DeviceToken: a client that drops must not
		// cancel the revocation below nor fail the user lookup.
		ctx, cancel := httpshared.DetachedCtx(c.Request.Context())
		defer cancel()
		claims, ok := auth.ClaimsFromCtx(c)
		if !ok {
			httpshared.RespondErrorMessage(c, http.StatusUnauthorized, errNotAuthenticated)
			return
		}
		user := accountForClaims(ctx, c, store, claims.UserID)
		if user == nil {
			return
		}
		if rejectInactiveAccount(ctx, c, store, user) {
			return
		}
		// A paired device must not shed amr=device by re-minting here.
		sign := tm.SignMedia
		if claims.AMR == auth.AMRDevice {
			sign = tm.SignDeviceMedia
		}
		token, exp, err := sign(user)
		if err != nil {
			httpshared.RespondErrorMessage(c, http.StatusInternalServerError, errTokenSigningFailed)
			return
		}
		c.JSON(http.StatusOK, gin.H{"token": token, "expiresAt": exp})
	}
}

// Logout handles POST /api/auth/logout — body: {refresh}
// incognitoCleanable is satisfied by history.Store and library.Store.
type incognitoCleanable interface {
	DeleteIncognito(ctx context.Context, userID int) error
	DeleteAllIncognito(ctx context.Context) error
}

// incognitoHeartbeats tracks the last heartbeat time per userID.
// Entries expire after incognitoTTL of inactivity; a background goroutine
// cleans up stale incognito data.
var (
	incognitoMu         sync.Mutex
	incognitoHeartbeats = make(map[int]time.Time)
	incognitoTTL        = time.Hour
)

// StartIncognitoReaper launches a background goroutine that checks for
// incognito sessions that have gone quiet (tab closed / crash) and deletes
// their data after incognitoTTL. Call once at startup.
func StartIncognitoReaper(cleaners ...incognitoCleanable) {
	for _, cl := range cleaners {
		_ = cl.DeleteAllIncognito(context.Background())
	}
	go reaperLoop(cleaners)
}

// StartIncognitoReaperLoop starts only the TTL loop, without the boot-time purge
// of every user's incognito rows. Used by edge nodes that share the database
// with a primary whose incognito sessions may still be live.
func StartIncognitoReaperLoop(cleaners ...incognitoCleanable) {
	go reaperLoop(cleaners)
}

func reaperLoop(cleaners []incognitoCleanable) {
	ticker := time.NewTicker(10 * time.Minute)
	defer ticker.Stop()
	for range ticker.C {
		expired := collectExpiredIncognito()
		purgeIncognito(cleaners, expired)
	}
}

func collectExpiredIncognito() []int {
	incognitoMu.Lock()
	defer incognitoMu.Unlock()
	expired := make([]int, 0)
	for uid, last := range incognitoHeartbeats {
		if time.Since(last) > incognitoTTL {
			expired = append(expired, uid)
		}
	}
	for _, uid := range expired {
		delete(incognitoHeartbeats, uid)
	}
	return expired
}

func purgeIncognito(cleaners []incognitoCleanable, uids []int) {
	for _, uid := range uids {
		for _, cl := range cleaners {
			_ = cl.DeleteIncognito(context.Background(), uid)
		}
	}
}

// IncognitoHeartbeat handles POST /api/user/incognito/heartbeat — the frontend
// sends this periodically while incognito mode is active to prevent TTL expiry.
func IncognitoHeartbeat() gin.HandlerFunc {
	return func(c *gin.Context) {
		claims, ok := auth.ClaimsFromCtx(c)
		if !ok {
			c.Status(http.StatusUnauthorized)
			return
		}
		incognitoMu.Lock()
		incognitoHeartbeats[claims.UserID] = time.Now()
		incognitoMu.Unlock()
		c.Status(http.StatusNoContent)
	}
}

func Logout(store *auth.Store, cleaners ...incognitoCleanable) gin.HandlerFunc {
	return func(c *gin.Context) {
		var req struct {
			Refresh string `json:"refresh"`
		}
		_ = c.ShouldBindJSON(&req)
		// Web no longer keeps the refresh in localStorage — fall back to the
		// httpOnly cookie (issue #201). Native clients still send the body.
		if req.Refresh == "" {
			req.Refresh = refreshFromCookie(c)
		}
		if req.Refresh != "" {
			// Logout often fires on page unload: the revocation must not be
			// droppable by the connection closing.
			rctx, rcancel := httpshared.DetachedCtx(c.Request.Context())
			defer rcancel()
			_ = store.ConsumeRefreshToken(rctx, req.Refresh)
		}
		// The cookie dies regardless of whether a token was presented.
		clearRefreshCookie(c)
		// Clean up any incognito history/library entries for this user.
		if claims, ok := auth.ClaimsFromCtx(c); ok {
			// Detached: privacy cleanup must finish even if the client drops now.
			ctx, cancel := httpshared.DetachedCtx(c.Request.Context())
			defer cancel()
			for _, cl := range cleaners {
				_ = cl.DeleteIncognito(ctx, claims.UserID)
			}
		}
		c.JSON(http.StatusOK, gin.H{"message": "logged out"})
	}
}

// ClearIncognito handles DELETE /api/user/incognito — deletes all incognito-flagged
// history and library entries for the authenticated user. Called by the frontend
// when the user disables incognito mode.
func ClearIncognito(cleaners ...incognitoCleanable) gin.HandlerFunc {
	return func(c *gin.Context) {
		claims, ok := auth.ClaimsFromCtx(c)
		if !ok {
			httpshared.RespondErrorMessage(c, http.StatusUnauthorized, "not authenticated")
			return
		}
		ctx, cancel := httpshared.DetachedCtx(c.Request.Context())
		defer cancel()
		for _, cl := range cleaners {
			if err := cl.DeleteIncognito(ctx, claims.UserID); err != nil {
				httpshared.RespondError(c, http.StatusInternalServerError, err)
				return
			}
		}
		c.JSON(http.StatusOK, gin.H{"message": "incognito data cleared"})
	}
}

// ListSessions handles POST /api/auth/sessions — body {refresh} (the caller's
// own token, used only to flag the current session). Returns the user's active
// sessions. POST (not GET) so the refresh token rides in the body, never a URL.
func ListSessions(store *auth.Store) gin.HandlerFunc {
	return func(c *gin.Context) {
		claims, ok := auth.ClaimsFromCtx(c)
		if !ok {
			httpshared.RespondErrorMessage(c, http.StatusUnauthorized, errNotAuthenticated)
			return
		}
		var req struct {
			Refresh string `json:"refresh"`
		}
		_ = c.ShouldBindJSON(&req)
		// The cookie is the web's refresh carrier now (issue #201); the body
		// token stays for native clients.
		if req.Refresh == "" {
			req.Refresh = refreshFromCookie(c)
		}
		sessions, err := store.ListSessions(c.Request.Context(), claims.UserID, req.Refresh)
		if err != nil {
			httpshared.RespondError(c, http.StatusInternalServerError, err)
			return
		}
		c.JSON(http.StatusOK, gin.H{"sessions": sessions})
	}
}

// RevokeSession handles DELETE /api/auth/sessions/:id — drops one session.
func RevokeSession(store *auth.Store) gin.HandlerFunc {
	return func(c *gin.Context) {
		claims, ok := auth.ClaimsFromCtx(c)
		if !ok {
			httpshared.RespondErrorMessage(c, http.StatusUnauthorized, errNotAuthenticated)
			return
		}
		ctx, cancel := httpshared.DetachedCtx(c.Request.Context())
		defer cancel()
		if err := store.RevokeSession(ctx, claims.UserID, c.Param("id")); err != nil {
			httpshared.RespondError(c, http.StatusInternalServerError, err)
			return
		}
		c.JSON(http.StatusOK, gin.H{"message": "session terminated"})
	}
}

// RevokeOtherSessions handles POST /api/auth/sessions/revoke-others — body
// {refresh} (the session to KEEP). Logs out every other device.
func RevokeOtherSessions(store *auth.Store) gin.HandlerFunc {
	return func(c *gin.Context) {
		claims, ok := auth.ClaimsFromCtx(c)
		if !ok {
			httpshared.RespondErrorMessage(c, http.StatusUnauthorized, errNotAuthenticated)
			return
		}
		var req struct {
			Refresh string `json:"refresh"`
		}
		if err := c.ShouldBindJSON(&req); err != nil {
			req.Refresh = ""
		}
		if req.Refresh == "" {
			req.Refresh = refreshFromCookie(c)
		}
		if req.Refresh == "" {
			httpshared.RespondErrorMessage(c, http.StatusBadRequest, "refresh token required")
			return
		}
		ctx, cancel := httpshared.DetachedCtx(c.Request.Context())
		defer cancel()
		n, err := store.RevokeOtherSessions(ctx, claims.UserID, req.Refresh)
		if err != nil {
			httpshared.RespondError(c, http.StatusInternalServerError, err)
			return
		}
		c.JSON(http.StatusOK, gin.H{"message": "other sessions terminated", "revoked": n})
	}
}

// Me handles GET /api/auth/me — returns the current user from JWT.
func Me(store *auth.Store) gin.HandlerFunc {
	return func(c *gin.Context) {
		claims, ok := auth.ClaimsFromCtx(c)
		if !ok {
			httpshared.RespondErrorMessage(c, http.StatusUnauthorized, errNotAuthenticated)
			return
		}
		user := accountForClaims(c.Request.Context(), c, store, claims.UserID)
		if user == nil {
			return
		}
		c.JSON(http.StatusOK, user)
	}
}

// ChangePassword handles POST /api/auth/password — the logged-in user changes
// their own password (must supply the current one). Every OTHER session and
// every paired device is revoked (a password change usually means "someone may
// know the old one"); the session of the optional refresh token is kept so
// this device stays logged in. Without it all sessions are revoked.
func ChangePassword(store *auth.Store) gin.HandlerFunc {
	return func(c *gin.Context) {
		claims, ok := auth.ClaimsFromCtx(c)
		if !ok {
			httpshared.RespondErrorMessage(c, http.StatusUnauthorized, errNotAuthenticated)
			return
		}
		var req struct {
			Current string `json:"current"`
			New     string `json:"new"`
			Refresh string `json:"refresh"`
		}
		if err := c.ShouldBindJSON(&req); err != nil || req.New == "" {
			httpshared.RespondErrorMessage(c, http.StatusBadRequest, "current and new password are required")
			return
		}
		if req.Refresh == "" {
			req.Refresh = refreshFromCookie(c)
		}
		if len(req.New) < 6 {
			httpshared.RespondErrorMessage(c, http.StatusBadRequest, "the new password must be at least 6 characters")
			return
		}
		// change + revoke are one security action: detached so a dropped client
		// cannot leave the other sessions alive under the new password.
		ctx, cancel := httpshared.DetachedCtx(c.Request.Context())
		defer cancel()
		if err := store.ChangePassword(ctx, claims.UserID, req.Current, req.New); err != nil {
			httpshared.RespondError(c, http.StatusBadRequest, err)
			return
		}
		revoked, err := revokeAccessAfterPasswordChange(ctx, store, claims.UserID, req.Refresh)
		if err != nil {
			httpshared.RespondError(c, http.StatusInternalServerError, err)
			return
		}
		c.JSON(http.StatusOK, gin.H{"message": "password changed", "revoked": revoked})
	}
}

// ─── MFA (TOTP) — opt-in per user ───────────────────────────────────────────
// MFA functions moved to auth_mfa.go

// ─── Admin-only user management ─────────────────────────────────────────────
// Admin/user/notification functions moved to auth_admin.go
