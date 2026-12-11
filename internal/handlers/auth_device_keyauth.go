package handlers

import (
	"context"
	"errors"
	"log/slog"
	"net/http"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/lgldsilva/jackui/internal/auth"
	"github.com/lgldsilva/jackui/internal/handlers/httpshared"
)

// Device-key authentication for the paired-device routes (#201, #377): a
// definitive refusal (401 invalid_device_key) is the ONLY answer on which a TV
// drops its key, so a transient failure must never look like one.

// codeInvalidDeviceKey is the only answer on which a paired device should drop
// its key: the key is unknown or revoked (or its user is gone). Any other
// failure is transient (503) and the key must be kept.
const codeInvalidDeviceKey = "invalid_device_key"

// deviceUnavailableMsg is the generic body of every transient device-auth
// failure; the cause is logged, never echoed.
const deviceUnavailableMsg = "device session temporarily unavailable"

// deviceKeyStore is what the "Authorization: Device …" routes need from
// *auth.Store; narrow so tests can inject transient database failures.
type deviceKeyStore interface {
	LookupDeviceKey(ctx context.Context, plain string) (*auth.DeviceKey, error)
}

type deviceSessionStore interface {
	deviceKeyStore
	CheckDevicePIN(ctx context.Context, k *auth.DeviceKey, pin string, now time.Time) error
	GetUserByID(ctx context.Context, id int) (*auth.User, error)
	UseDeviceKey(ctx context.Context, id int64, ip string) (auth.Status, auth.Role, error)
}

// deviceTokenStore is what DeviceToken needs: load the approver, persist the key.
type deviceTokenStore interface {
	GetUserByID(ctx context.Context, id int) (*auth.User, error)
	CreateDeviceKey(ctx context.Context, userID int, meta auth.DeviceKeyMeta) (string, int64, error)
}

type deviceProfilesStore interface {
	deviceKeyStore
	DeviceProfiles(ctx context.Context, callerID int64) ([]auth.DeviceKey, error)
}

// deviceKeyAuth resolves the "Authorization: Device …" key; on failure it
// writes 401 invalid_device_key (unknown/revoked key) or 503 (anything else).
func deviceKeyAuth(c *gin.Context, store deviceKeyStore) (*auth.DeviceKey, bool) {
	k, err := store.LookupDeviceKey(c.Request.Context(), auth.DeviceKeyFromHeader(c))
	if err != nil {
		respondDeviceKeyError(c, "lookup device key", err, auth.ErrDeviceKeyInvalid)
		return nil, false
	}
	return k, true
}

// respondDeviceKeyError answers 401 invalid_device_key when err is one of the
// definitive sentinels, so the device drops its key; any other error (e.g. the
// database restarting) is a 503 with a generic message — logged, never echoed.
func respondDeviceKeyError(c *gin.Context, op string, err error, definitive ...error) {
	for _, d := range definitive {
		if errors.Is(err, d) {
			httpshared.RespondErrorMessageFields(c, http.StatusUnauthorized, auth.ErrDeviceKeyInvalid.Error(),
				gin.H{httpshared.CodeField: codeInvalidDeviceKey})
			return
		}
	}
	respondDeviceUnavailable(c, op, err)
}

// respondDeviceUnavailable is the transient-failure answer (503, key kept); a
// client that hung up gets a bodiless 499 instead, without the log noise.
func respondDeviceUnavailable(c *gin.Context, op string, err error) {
	if httpshared.AbortIfClientGone(c, err) {
		return
	}
	slog.WarnContext(c.Request.Context(), "device auth: "+op+" failed", "err", err)
	httpshared.RespondErrorMessage(c, http.StatusServiceUnavailable, deviceUnavailableMsg)
}

// respondDeviceInternal is a non-transient server fault on a device route: a
// generic 500 — the cause is logged, never echoed.
func respondDeviceInternal(c *gin.Context, op string, err error) {
	if httpshared.AbortIfClientGone(c, err) {
		return
	}
	slog.ErrorContext(c.Request.Context(), "device auth: "+op+" failed", "err", err)
	httpshared.RespondErrorMessage(c, http.StatusInternalServerError, "internal error")
}
