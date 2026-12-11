package handlers

import (
	"context"
	"encoding/base64"
	"log"
	"net/http"

	"github.com/gin-gonic/gin"
	"github.com/go-webauthn/webauthn/webauthn"
	"github.com/lgldsilva/jackui/internal/auth"
	"github.com/lgldsilva/jackui/internal/handlers/httpshared"
)

// Passkey (WebAuthn) handlers. A ceremony is two requests: a "begin" that mints
// the challenge options + an opaque session id, and a "finish" that posts the
// authenticator's raw response (in the request BODY, which go-webauthn parses
// directly) plus the session id (carried in ?session= so the body stays the raw
// credential). Registration is authenticated; login is public and issues tokens.

// PasskeyRegisterBegin handles POST /api/auth/passkey/register/begin (authed).
func PasskeyRegisterBegin(store *auth.Store, wa *auth.WAManager) gin.HandlerFunc {
	return func(c *gin.Context) {
		claims, ok := auth.ClaimsFromCtx(c)
		if !ok {
			httpshared.RespondErrorMessage(c, http.StatusUnauthorized, errNotAuthenticated)
			return
		}
		if wa == nil {
			httpshared.RespondErrorMessage(c, http.StatusServiceUnavailable, ErrWebAuthnNotConfigF)
			return
		}
		creds, _ := store.Credentials(c.Request.Context(), claims.UserID)
		opts, session, err := wa.BeginRegister(claims.UserID, claims.Username, creds)
		if err != nil {
			httpshared.RespondError(c, http.StatusInternalServerError, err)
			return
		}
		c.JSON(http.StatusOK, gin.H{"options": opts, "session": session})
	}
}

// PasskeyRegisterFinish handles POST /api/auth/passkey/register/finish?session=ID (authed).
func PasskeyRegisterFinish(store *auth.Store, wa *auth.WAManager) gin.HandlerFunc {
	return func(c *gin.Context) {
		claims, ok := auth.ClaimsFromCtx(c)
		if !ok {
			httpshared.RespondErrorMessage(c, http.StatusUnauthorized, errNotAuthenticated)
			return
		}
		if wa == nil {
			httpshared.RespondErrorMessage(c, http.StatusServiceUnavailable, ErrWebAuthnNotConfig)
			return
		}
		creds, _ := store.Credentials(c.Request.Context(), claims.UserID)
		cred, err := wa.FinishRegister(claims.UserID, claims.Username, creds, c.Query("session"), c.Request)
		if err != nil {
			httpshared.RespondError(c, http.StatusBadRequest, err)
			return
		}
		if err := store.AddCredential(c.Request.Context(), claims.UserID, cred); err != nil {
			httpshared.RespondError(c, http.StatusInternalServerError, err)
			return
		}
		c.JSON(http.StatusOK, gin.H{"message": "passkey added"})
	}
}

// PasskeyLoginBegin handles POST /api/auth/passkey/login/begin (public) — body {username}.
func PasskeyLoginBegin(store *auth.Store, wa *auth.WAManager) gin.HandlerFunc {
	return func(c *gin.Context) {
		if wa == nil {
			httpshared.RespondErrorMessage(c, http.StatusServiceUnavailable, ErrWebAuthnNotConfig)
			return
		}
		var req struct {
			Username string `json:"username"`
		}
		if err := c.ShouldBindJSON(&req); err != nil || req.Username == "" {
			httpshared.RespondErrorMessage(c, http.StatusBadRequest, "username required")
			return
		}
		user, err := store.GetUserByUsername(c.Request.Context(), req.Username)
		// Neutral response shape, but a passkey login needs the credential list to
		// build the assertion challenge — so an unknown user / no-passkey can't be
		// fully hidden here. Return a generic error without leaking which case it is.
		if err != nil || user == nil {
			httpshared.RespondErrorMessage(c, http.StatusUnauthorized, "passkey unavailable for this user")
			return
		}
		creds, _ := store.Credentials(c.Request.Context(), user.ID)
		if len(creds) == 0 {
			httpshared.RespondErrorMessage(c, http.StatusUnauthorized, "passkey unavailable for this user")
			return
		}
		opts, session, err := wa.BeginLogin(user.ID, user.Username, creds)
		if err != nil {
			httpshared.RespondError(c, http.StatusInternalServerError, err)
			return
		}
		c.JSON(http.StatusOK, gin.H{"options": opts, "session": session, "userId": user.ID})
	}
}

// PasskeyLoginFinish handles POST /api/auth/passkey/login/finish?session=ID&uid=N (public).
func PasskeyLoginFinish(store *auth.Store, tm *auth.TokenManager, wa *auth.WAManager) gin.HandlerFunc {
	return func(c *gin.Context) {
		if wa == nil {
			httpshared.RespondErrorMessage(c, http.StatusServiceUnavailable, ErrWebAuthnNotConfig)
			return
		}
		// The assertion JSON is the body go-webauthn parses (we must NOT consume it
		// with ShouldBindJSON), so the username + flags ride in the query string.
		user, err := store.GetUserByUsername(c.Request.Context(), c.Query("username"))
		if err != nil || user == nil {
			httpshared.RespondErrorMessage(c, http.StatusUnauthorized, "passkey authentication failed")
			return
		}
		switch user.Status {
		case auth.StatusActive, auth.StatusLegacyActive:
		case auth.StatusPending:
			httpshared.RespondErrorMessageFields(c, http.StatusForbidden, "account awaiting approval", gin.H{"status": "pending"})
			return
		default: // disabled, or an unknown status: fail closed
			respondIfInactive(c, user.Status)
			return
		}
		creds, _ := store.Credentials(c.Request.Context(), user.ID)
		cred, err := wa.FinishLogin(user.ID, user.Username, creds, c.Query("session"), c.Request)
		if err != nil {
			httpshared.RespondErrorMessage(c, http.StatusUnauthorized, "passkey authentication failed")
			return
		}
		// Persist the advanced sign counter (clone-detection state).
		persistCredential(c.Request.Context(), store, cred)

		access, exp, err := tm.SignAccess(user)
		if err != nil {
			httpshared.RespondErrorMessage(c, http.StatusInternalServerError, errTokenSigningFailed)
			return
		}
		ttl := refreshTTLNormal
		if c.Query("remember") == "1" {
			ttl = refreshTTLRemember
		}
		refresh, err := store.CreateRefreshToken(c.Request.Context(), user.ID, ttl, ttl == refreshTTLRemember, c.Request.UserAgent(), c.ClientIP())
		if err != nil {
			httpshared.RespondError(c, http.StatusInternalServerError, err)
			return
		}
		writeTokens(c, tokenResp{Access: access, Refresh: refresh, ExpiresAt: exp, User: user}, ttl == refreshTTLRemember)
	}
}

// PasskeyList handles GET /api/auth/passkey (authed) — returns the user's
// registered passkeys (base64url ids only; the public keys aren't exposed).
func PasskeyList(store *auth.Store) gin.HandlerFunc {
	return func(c *gin.Context) {
		claims, ok := auth.ClaimsFromCtx(c)
		if !ok {
			httpshared.RespondErrorMessage(c, http.StatusUnauthorized, errNotAuthenticated)
			return
		}
		creds, _ := store.Credentials(c.Request.Context(), claims.UserID)
		out := make([]gin.H, 0, len(creds))
		for _, cr := range creds {
			out = append(out, gin.H{"id": base64.RawURLEncoding.EncodeToString(cr.ID)})
		}
		c.JSON(http.StatusOK, gin.H{"passkeys": out})
	}
}

// PasskeyDelete handles DELETE /api/auth/passkey/:id (authed) — id is base64url.
func PasskeyDelete(store *auth.Store) gin.HandlerFunc {
	return func(c *gin.Context) {
		claims, ok := auth.ClaimsFromCtx(c)
		if !ok {
			httpshared.RespondErrorMessage(c, http.StatusUnauthorized, errNotAuthenticated)
			return
		}
		if err := store.DeleteCredential(c.Request.Context(), claims.UserID, c.Param("id")); err != nil {
			httpshared.RespondError(c, http.StatusInternalServerError, err)
			return
		}
		c.JSON(http.StatusOK, gin.H{"message": "passkey removida"})
	}
}

// persistCredential stores the advanced sign counter (clone detection). It is
// detached from the request: FinishLogin already accepted the assertion, so a
// client that drops now must not skip the counter advance.
func persistCredential(parent context.Context, store *auth.Store, cred *webauthn.Credential) {
	ctx, cancel := httpshared.DetachedCtx(parent)
	defer cancel()
	if err := store.UpdateCredential(ctx, cred); err != nil {
		log.Printf("auth: passkey sign-counter update failed: %v", err)
	}
}
