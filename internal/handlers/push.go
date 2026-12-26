package handlers

import (
	"errors"
	"log"
	"net/http"
	"strconv"

	"github.com/gin-gonic/gin"
	"github.com/lgldsilva/jackui/internal/auth"
	"github.com/lgldsilva/jackui/internal/handlers/httpshared"
	"github.com/lgldsilva/jackui/internal/push"
)

const errPushDisabled = "push notifications unavailable"

// PushVapidKey — GET /api/push/vapid. The VAPID public key the browser needs
// for PushManager.subscribe.
func PushVapidKey(sender *push.Sender) gin.HandlerFunc {
	return func(c *gin.Context) {
		if sender == nil {
			httpshared.RespondErrorMessage(c, http.StatusServiceUnavailable, errPushDisabled)
			return
		}
		c.JSON(http.StatusOK, gin.H{"key": sender.PublicKey()})
	}
}

type pushSubscribeInput struct {
	Endpoint string `json:"endpoint"`
	Keys     struct {
		P256dh string `json:"p256dh"`
		Auth   string `json:"auth"`
	} `json:"keys"`
}

// PushSubscribe — POST /api/push/subscribe. Body mirrors the browser's
// PushSubscription.toJSON().
func PushSubscribe(store *push.Store) gin.HandlerFunc {
	return func(c *gin.Context) {
		if store == nil {
			httpshared.RespondErrorMessage(c, http.StatusServiceUnavailable, errPushDisabled)
			return
		}
		var in pushSubscribeInput
		if err := c.BindJSON(&in); err != nil {
			httpshared.RespondError(c, http.StatusBadRequest, err)
			return
		}
		// The server POSTs to this endpoint later with the VAPID Authorization
		// header — an internal URL here would be an authenticated SSRF. Gate it
		// at subscribe time (the sender re-checks at send time too).
		if err := push.ValidateEndpoint(in.Endpoint); err != nil {
			httpshared.RespondErrorMessage(c, http.StatusBadRequest, err.Error())
			return
		}
		userID, _, _ := auth.UserIDFromCtx(c)
		if err := store.Subscribe(c.Request.Context(), userID, in.Endpoint, in.Keys.P256dh, in.Keys.Auth); err != nil {
			status := http.StatusBadRequest
			if errors.Is(err, push.ErrEndpointTaken) {
				status = http.StatusConflict
			}
			httpshared.RespondError(c, status, err)
			return
		}
		c.JSON(http.StatusOK, gin.H{"status": "ok"})
	}
}

// PushUnsubscribe — POST /api/push/unsubscribe. Removes the browser endpoint.
func PushUnsubscribe(store *push.Store) gin.HandlerFunc {
	return func(c *gin.Context) {
		if store == nil {
			httpshared.RespondErrorMessage(c, http.StatusServiceUnavailable, errPushDisabled)
			return
		}
		var in struct {
			Endpoint string `json:"endpoint"`
		}
		if err := c.BindJSON(&in); err != nil || in.Endpoint == "" {
			httpshared.RespondErrorMessage(c, http.StatusBadRequest, "endpoint is required")
			return
		}
		userID, _, _ := auth.UserIDFromCtx(c)
		if err := store.Unsubscribe(c.Request.Context(), userID, in.Endpoint); err != nil {
			httpshared.RespondError(c, http.StatusInternalServerError, err)
			return
		}
		c.JSON(http.StatusOK, gin.H{"status": "ok"})
	}
}

// PushRelease — POST /api/auth/push/release. Unbinds the calling browser from
// whichever account it notifies. Public on purpose: signing out must work with
// an expired or revoked session, so the proof is the full subscription
// (endpoint + keys), not the JWT. The answer never tells whether it existed.
func PushRelease(store *push.Store) gin.HandlerFunc {
	return func(c *gin.Context) {
		if store == nil {
			httpshared.RespondErrorMessage(c, http.StatusServiceUnavailable, errPushDisabled)
			return
		}
		var in pushSubscribeInput
		if err := c.ShouldBindJSON(&in); err != nil || in.Endpoint == "" || in.Keys.P256dh == "" || in.Keys.Auth == "" {
			httpshared.RespondErrorMessage(c, http.StatusBadRequest, "endpoint and keys are required")
			return
		}
		// Detached: signing out often races the page unload.
		ctx, cancel := httpshared.DetachedCtx(c.Request.Context())
		defer cancel()
		if err := store.Release(ctx, in.Endpoint, in.Keys.P256dh, in.Keys.Auth); err != nil {
			log.Printf("push: release failed: %v", err)
			httpshared.RespondErrorMessage(c, http.StatusInternalServerError, "could not release the push subscription")
			return
		}
		c.Status(http.StatusNoContent)
	}
}

// PushMine — GET /api/push/mine?id=<hex sha256 of the endpoint>. Whether this
// browser's subscription notifies the caller, and nobody else.
func PushMine(store *push.Store) gin.HandlerFunc {
	return func(c *gin.Context) {
		if store == nil {
			httpshared.RespondErrorMessage(c, http.StatusServiceUnavailable, errPushDisabled)
			return
		}
		userID, _, _ := auth.UserIDFromCtx(c)
		mine, err := store.OwnsID(c.Request.Context(), userID, c.Query("id"))
		if err != nil {
			httpshared.RespondError(c, http.StatusInternalServerError, err)
			return
		}
		c.JSON(http.StatusOK, gin.H{"mine": mine})
	}
}

// NotificationsList — GET /api/notifications[?limit=]. The in-app feed plus
// the unread badge count.
func NotificationsList(store *push.Store) gin.HandlerFunc {
	return func(c *gin.Context) {
		if store == nil {
			c.JSON(http.StatusOK, gin.H{"items": []push.Notification{}, "unread": 0})
			return
		}
		userID, _, _ := auth.UserIDFromCtx(c)
		limit, _ := strconv.Atoi(c.Query("limit"))
		items, err := store.Notifications(c.Request.Context(), userID, limit)
		if err != nil {
			httpshared.RespondError(c, http.StatusInternalServerError, err)
			return
		}
		unread, _ := store.UnreadCount(c.Request.Context(), userID)
		c.JSON(http.StatusOK, gin.H{"items": items, "unread": unread})
	}
}

// NotificationsMarkRead — POST /api/notifications/read. Marks the whole feed
// as read (the bell clears when opened).
func NotificationsMarkRead(store *push.Store) gin.HandlerFunc {
	return func(c *gin.Context) {
		if store == nil {
			c.JSON(http.StatusOK, gin.H{"status": "ok"})
			return
		}
		userID, _, _ := auth.UserIDFromCtx(c)
		if err := store.MarkAllRead(c.Request.Context(), userID); err != nil {
			httpshared.RespondError(c, http.StatusInternalServerError, err)
			return
		}
		c.JSON(http.StatusOK, gin.H{"status": "ok"})
	}
}
