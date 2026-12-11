package handlers

import (
	"context"
	"errors"
	"net/http"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/lgldsilva/jackui/internal/auth"
	"github.com/lgldsilva/jackui/internal/handlers/httpshared"
)

// loadApprover loads the user who approved the pairing. A deleted or inactive
// approver is the terminal RFC 8628 access_denied; a failure to load it (the
// database restarting) is a transient 503 code=pairing_consumed (DeviceToken
// already consumed the code) — never a denial, never echoed. Pairing requires
// StatusActive exactly: stricter than respondIfInactive, a legacy-empty
// approver (auth.StatusLegacyActive) cannot pair a NEW device.
func loadApprover(ctx context.Context, c *gin.Context, store deviceTokenStore, userID int) (*auth.User, bool) {
	user, err := store.GetUserByID(ctx, userID)
	switch {
	case errors.Is(err, auth.ErrUserNotFound):
	case err != nil:
		respondPairingConsumed(c, http.StatusServiceUnavailable, deviceUnavailableMsg, "load device approver", err)
		return nil, false
	case user.Status == auth.StatusActive:
		return user, true
	}
	httpshared.RespondErrorMessage(c, http.StatusBadRequest, auth.DeviceErrDenied)
	return nil, false
}

func checkDevicePIN(c *gin.Context, store deviceSessionStore, k *auth.DeviceKey, pin string) bool {
	// The attempt is charged in the database before the PIN is compared; a
	// client that disconnects after guessing must still pay for the guess, so
	// the check is detached from the request.
	ctx, cancel := httpshared.DetachedCtx(c.Request.Context())
	defer cancel()
	err := store.CheckDevicePIN(ctx, k, pin, time.Now())
	switch {
	case err == nil:
		return true
	case errors.Is(err, auth.ErrDevicePINRequired), errors.Is(err, auth.ErrDevicePINInvalid):
		httpshared.RespondErrorFields(c, http.StatusUnauthorized, err, gin.H{"pinRequired": true})
	case errors.Is(err, auth.ErrDevicePINLocked):
		httpshared.RespondErrorFields(c, http.StatusTooManyRequests, err, gin.H{"pinRequired": true})
	default:
		// ErrDeviceKeyInvalid: revoked (or its user deleted) since the lookup.
		respondDeviceKeyError(c, "check device PIN", err, auth.ErrDeviceKeyInvalid)
	}
	return false
}

// claimDeviceKeyUse is the last check before a session is signed: the key may
// have been revoked (or its user deleted, disabled or demoted) since it was
// looked up. UseDeviceKey re-reads all of it in one statement; user is
// refreshed with the current status and role, so nothing is signed from the
// copy loaded earlier.
func claimDeviceKeyUse(c *gin.Context, store deviceSessionStore, k *auth.DeviceKey, user *auth.User) bool {
	status, role, err := store.UseDeviceKey(c.Request.Context(), k.ID, c.ClientIP())
	if err != nil {
		respondDeviceKeyError(c, "record device key use", err, auth.ErrDeviceKeyInvalid)
		return false
	}
	if respondIfInactive(c, status) {
		return false
	}
	user.Status, user.Role = status, role
	return true
}
