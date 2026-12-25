package handlers

import (
	"context"
	"errors"
	"fmt"
	"html"
	"log"
	"net/http"
	"strings"
	"time"

	"github.com/gin-gonic/gin"

	"github.com/lgldsilva/jackui/internal/auth"
	"github.com/lgldsilva/jackui/internal/handlers/httpshared"
	"github.com/lgldsilva/jackui/internal/mailer"
)

const (
	inviteTTL = 7 * 24 * time.Hour
	verifyTTL = 24 * time.Hour
	resetTTL  = 1 * time.Hour
)

// baseURL resolves the public base URL for building email links from trusted
// configuration only. Request headers and host data are attacker-controlled.
func baseURL(_ *gin.Context, configured string) string {
	return strings.TrimRight(strings.TrimSpace(configured), "/")
}

// logSafeLink strips the query string before a link reaches the logs: the query
// carries the live single-use token (reset/verify/invite), and anyone with log
// visibility could otherwise redeem it (account takeover — the forgot flow is
// unauthenticated). The bare path keeps the flow identifiable; delivering the
// real link is SMTP's job, so a broken configuration says so instead.
func logSafeLink(link string) string {
	if i := strings.IndexByte(link, '?'); i >= 0 {
		return link[:i] + "?<redacted>"
	}
	return link
}

// notify sends an email link. Always best-effort; never blocks the response.
// The link is NEVER logged — not on SMTP failure, not when SMTP is off —
// because it embeds a live single-use token.
func notify(mlr *mailer.Mailer, to, subject, intro, link string) {
	body := fmt.Sprintf(
		`<p>%s</p><p><a href="%s">%s</a></p><p style="color:#888;font-size:12px">If you did not request this, ignore this email.</p>`,
		html.EscapeString(intro), html.EscapeString(link), html.EscapeString(link),
	)
	if mlr != nil && mlr.Enabled() && to != "" {
		if err := mlr.Send(to, subject, body); err != nil {
			log.Printf("auth: email to %s failed (%v) — check SMTP configuration; link: %s",
				httpshared.SanitizeForLog(to), err, httpshared.SanitizeForLog(logSafeLink(link)))
		}
		return
	}
	// No SMTP: say so instead of logging the link (the token in a logged link
	// is an account takeover for anyone with log visibility).
	log.Printf("auth: [no-smtp] %s for %s → %s (link not logged: carries a live token)",
		httpshared.SanitizeForLog(subject), httpshared.SanitizeForLog(to), httpshared.SanitizeForLog(logSafeLink(link)))
}

type registerReq struct {
	Username string `json:"username"`
	Email    string `json:"email"`
	Password string `json:"password"`
	Invite   string `json:"invite"`
}

// Register handles POST /api/auth/register (public). Invite token → active
// account; no invite → pending (awaits admin approval). Either way a
// confirmation email is sent. Username/email must be free.
func Register(store *auth.Store, mlr *mailer.Mailer, cfgBaseURL string) gin.HandlerFunc {
	return func(c *gin.Context) {
		registerHandler(c, store, mlr, cfgBaseURL)
	}
}

func registerHandler(c *gin.Context, store *auth.Store, mlr *mailer.Mailer, cfgBaseURL string) {
	var req registerReq
	if err := c.ShouldBindJSON(&req); err != nil {
		httpshared.RespondErrorMessage(c, http.StatusBadRequest, httpshared.ErrInvalidData)
		return
	}
	req.Username = strings.TrimSpace(req.Username)
	req.Email = strings.TrimSpace(strings.ToLower(req.Email))
	if req.Username == "" || req.Email == "" || len(req.Password) < 6 {
		httpshared.RespondErrorMessage(c, http.StatusBadRequest, "username, email and password (≥6) are required")
		return
	}
	// Account creation (and, with an invite, its redemption) plus the verify
	// token must not depend on the client staying connected.
	ctx, cancel := httpshared.DetachedCtx(c.Request.Context())
	defer cancel()
	taken, err := store.Exists(ctx, req.Username, req.Email)
	if err != nil {
		httpshared.RespondError(c, http.StatusInternalServerError, err)
		return
	}
	if taken {
		httpshared.RespondErrorMessage(c, http.StatusConflict, "username or email already registered")
		return
	}

	status, invited := auth.StatusPending, req.Invite != ""
	var uid int
	if invited {
		status = auth.StatusActive
		uid, err = store.CreateUserWithInvite(ctx, req.Invite, req.Username, req.Email, req.Password, auth.RoleUser)
	} else {
		uid, err = store.CreateUserFull(ctx, req.Username, req.Email, req.Password, auth.RoleUser, status)
	}
	if errors.Is(err, auth.ErrInviteInvalid) {
		httpshared.RespondError(c, http.StatusBadRequest, err)
		return
	}
	if auth.IsTaken(err) {
		httpshared.RespondErrorMessage(c, http.StatusConflict, "username or email already registered")
		return
	}
	if err != nil {
		httpshared.RespondError(c, http.StatusInternalServerError, err)
		return
	}

	sendVerifyEmail(ctx, store, mlr, c, cfgBaseURL, uid, req.Email)

	msg := "Account created. Confirm your email and wait for an admin's approval."
	if invited {
		msg = "Account created. Confirm your email — you can sign in right away."
	}
	c.JSON(http.StatusOK, gin.H{"status": string(status), "invited": invited, "message": msg})
}

func sendVerifyEmail(ctx context.Context, store *auth.Store, mlr *mailer.Mailer, c *gin.Context, cfgBaseURL string, id int, email string) {
	base := baseURL(c, cfgBaseURL)
	if base == "" {
		return
	}
	if tok, terr := store.CreateToken(ctx, auth.TokenVerifyEmail, id, email, verifyTTL); terr == nil {
		link := base + "/verify-email?token=" + tok
		notify(mlr, email, "JackUI — confirm your email", "Confirm your email to finish signing up:", link)
	}
}

// Invite handles POST /api/auth/invite (admin). Generates an invite link; emails
// it when an address is given + SMTP is on. Always returns the link so the admin
// can share it manually.
func Invite(store *auth.Store, mlr *mailer.Mailer, cfgBaseURL string) gin.HandlerFunc {
	return func(c *gin.Context) {
		var req struct {
			Email string    `json:"email"`
			Role  auth.Role `json:"role"`
		}
		_ = c.ShouldBindJSON(&req)
		req.Email = strings.TrimSpace(strings.ToLower(req.Email))
		if req.Role == "" {
			req.Role = auth.RoleUser
		}
		if req.Role != auth.RoleUser && req.Role != auth.RoleGuest {
			httpshared.RespondErrorMessage(c, http.StatusBadRequest, "invites can only create user or guest accounts")
			return
		}
		base := baseURL(c, cfgBaseURL)
		if base == "" {
			httpshared.RespondErrorMessage(c, http.StatusInternalServerError, "public base URL not configured")
			return
		}
		tok, err := store.CreateInvite(c.Request.Context(), req.Email, req.Role, inviteTTL)
		if err != nil {
			httpshared.RespondError(c, http.StatusInternalServerError, err)
			return
		}
		link := base + "/register?invite=" + tok
		if req.Email != "" {
			notify(mlr, req.Email, "JackUI — invite", "You have been invited to JackUI. Create your account:", link)
		}
		c.JSON(http.StatusOK, gin.H{"link": link})
	}
}

// VerifyEmail handles POST /api/auth/verify-email (public). Confirms the address.
func VerifyEmail(store *auth.Store) gin.HandlerFunc {
	return func(c *gin.Context) {
		var req struct {
			Token string `json:"token"`
		}
		if err := c.ShouldBindJSON(&req); err != nil || req.Token == "" {
			httpshared.RespondErrorMessage(c, http.StatusBadRequest, "token required")
			return
		}
		// Spending the token and flipping the flag are one transactional action,
		// detached so a dropped client cannot interrupt it.
		ctx, cancel := httpshared.DetachedCtx(c.Request.Context())
		defer cancel()
		if err := store.VerifyEmailWithToken(ctx, req.Token); err != nil {
			httpshared.RespondError(c, http.StatusBadRequest, err)
			return
		}
		c.JSON(http.StatusOK, gin.H{"message": "email confirmed"})
	}
}

// Forgot handles POST /api/auth/forgot (public). Emails a reset link if the
// address exists. ALWAYS returns a neutral 200 — never reveals whether the email
// is registered.
func Forgot(store *auth.Store, mlr *mailer.Mailer, cfgBaseURL string) gin.HandlerFunc {
	return func(c *gin.Context) {
		var req struct {
			Email string `json:"email"`
		}
		_ = c.ShouldBindJSON(&req)
		email := strings.TrimSpace(strings.ToLower(req.Email))
		if u, _ := store.GetUserByEmail(c.Request.Context(), email); u != nil {
			base := baseURL(c, cfgBaseURL)
			if base != "" {
				if tok, terr := store.CreateToken(c.Request.Context(), auth.TokenResetPassword, u.ID, email, resetTTL); terr == nil {
					link := base + "/reset-password?token=" + tok
					notify(mlr, email, "JackUI — password recovery", "To reset your password, go to:", link)
				}
			}
		}
		c.JSON(http.StatusOK, gin.H{"message": "If the email is registered, we have sent a recovery link."})
	}
}

// Reset handles POST /api/auth/reset (public). Consumes a reset token + sets the
// new password, then revokes every session and paired device: this is how a
// victim recovers a compromised account, so it must cut the attacker off.
func Reset(store *auth.Store) gin.HandlerFunc {
	return func(c *gin.Context) {
		var req struct {
			Token    string `json:"token"`
			Password string `json:"password"`
		}
		if err := c.ShouldBindJSON(&req); err != nil || req.Token == "" || len(req.Password) < 6 {
			httpshared.RespondErrorMessage(c, http.StatusBadRequest, "token and new password (≥6) are required")
			return
		}
		// consume + set + revoke must land together even if the client drops
		// mid-way: a password set without the revocation would leave a
		// compromised account's sessions alive.
		ctx, cancel := httpshared.DetachedCtx(c.Request.Context())
		defer cancel()
		ti, err := store.ConsumeToken(ctx, req.Token, auth.TokenResetPassword)
		if err != nil {
			httpshared.RespondError(c, http.StatusBadRequest, err)
			return
		}
		if err := store.SetPassword(ctx, ti.UserID, req.Password); err != nil {
			httpshared.RespondError(c, http.StatusInternalServerError, err)
			return
		}
		if err := revokeAllAccess(ctx, store, ti.UserID); err != nil {
			httpshared.RespondError(c, http.StatusInternalServerError, err)
			return
		}
		c.JSON(http.StatusOK, gin.H{"message": "password reset"})
	}
}
