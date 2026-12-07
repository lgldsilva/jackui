package handlers

import (
	"context"
	"errors"
	"log/slog"
	"net/http"
	"time"

	"github.com/gin-gonic/gin"

	"github.com/lgldsilva/jackui/internal/handlers/httpshared"
	"github.com/lgldsilva/jackui/internal/publicationdrive"
	"github.com/lgldsilva/jackui/internal/publicationintent"
	"github.com/lgldsilva/jackui/internal/publicationrequest"
)

// PublicationUserDeps are what the user-facing publication routes need.
type PublicationUserDeps struct {
	Publisher interface {
		PublishDownload(ctx context.Context, userID int64, downloadID int, account, logical string) (publicationintent.Intent, error)
	}
	Intents interface {
		ForOwner(ctx context.Context, owner int64, limit int) ([]publicationintent.Intent, error)
	}
	Destinations interface {
		GrantedTo(ctx context.Context, userID int64) ([]publicationdrive.UserDestination, error)
	}
	// UserOf returns the authenticated caller (auth.UserIDFromCtx).
	UserOf func(*gin.Context) (int64, bool)
}

// RegisterPublicationUser mounts the routes a signed-in user publishes
// with; everything is scoped to the caller, and the anonymous user 0 gets
// 401:
//
//	GET  /publication/destinations   destinations the caller may publish to
//	GET  /publication/intents        the caller's publications, newest first
//	POST /publication/intents        {downloadId, accountId, logicalId}
func RegisterPublicationUser(g *gin.RouterGroup, deps PublicationUserDeps) {
	p := g.Group("/publication", publicationCaller(deps.UserOf))
	p.GET("/destinations", func(c *gin.Context) {
		list, err := deps.Destinations.GrantedTo(c.Request.Context(), c.GetInt64(publicationUserKey))
		if err != nil {
			publicationInternal(c, err)
			return
		}
		c.JSON(http.StatusOK, list)
	})
	p.GET("/intents", func(c *gin.Context) {
		list, err := deps.Intents.ForOwner(c.Request.Context(), c.GetInt64(publicationUserKey), 100)
		if err != nil {
			publicationInternal(c, err)
			return
		}
		out := make([]publicationView, 0, len(list))
		for _, in := range list {
			out = append(out, viewOf(in))
		}
		c.JSON(http.StatusOK, out)
	})
	p.POST("/intents", func(c *gin.Context) {
		var req struct {
			DownloadID int    `json:"downloadId"`
			AccountID  string `json:"accountId"`
			LogicalID  string `json:"logicalId"`
		}
		if err := c.ShouldBindJSON(&req); err != nil {
			httpshared.RespondErrorMessage(c, http.StatusBadRequest, "invalid publication request")
			return
		}
		in, err := deps.Publisher.PublishDownload(c.Request.Context(), c.GetInt64(publicationUserKey), req.DownloadID, req.AccountID, req.LogicalID)
		if err != nil {
			respondPublication(c, err)
			return
		}
		c.JSON(http.StatusCreated, viewOf(in))
	})
}

const publicationUserKey = "publicationUserID"

func publicationCaller(userOf func(*gin.Context) (int64, bool)) gin.HandlerFunc {
	return func(c *gin.Context) {
		user, ok := userOf(c)
		if !ok || user <= 0 {
			httpshared.RespondErrorMessage(c, http.StatusUnauthorized, "sign in to publish")
			c.Abort()
			return
		}
		c.Set(publicationUserKey, user)
		c.Next()
	}
}

// publicationView is what a user sees of an intent: no source path, no
// Drive file or revision id, no node.
type publicationView struct {
	ID          string    `json:"id"`
	State       string    `json:"state"`
	AccountID   string    `json:"accountId"`
	LogicalID   string    `json:"logicalId"`
	AssetID     string    `json:"assetId"`
	ContentSize int64     `json:"contentSize"`
	Failure     string    `json:"failure,omitempty"`
	CreatedAt   time.Time `json:"createdAt"`
	UpdatedAt   time.Time `json:"updatedAt"`
}

func viewOf(in publicationintent.Intent) publicationView {
	return publicationView{ID: in.ID, State: string(in.State), AccountID: in.TargetAccountID, LogicalID: in.DestinationID,
		AssetID: in.AssetID, ContentSize: in.ContentSize, Failure: in.Failure, CreatedAt: in.CreatedAt, UpdatedAt: in.UpdatedAt}
}

func respondPublication(c *gin.Context, err error) {
	switch {
	case errors.Is(err, publicationrequest.ErrInvalid):
		httpshared.RespondErrorMessage(c, http.StatusBadRequest, "invalid publication request")
	case errors.Is(err, publicationrequest.ErrNotFound):
		httpshared.RespondErrorMessage(c, http.StatusNotFound, "download not found")
	case errors.Is(err, publicationrequest.ErrNotReady):
		httpshared.RespondErrorMessage(c, http.StatusConflict, "the download is not a completed single file")
	case errors.Is(err, publicationrequest.ErrDuplicate):
		httpshared.RespondErrorMessage(c, http.StatusConflict, "this file is already published to a destination with that name")
	case errors.Is(err, publicationrequest.ErrSource):
		httpshared.RespondErrorMessage(c, http.StatusUnprocessableEntity, "this node cannot prove the file against its .torrent")
	case errors.Is(err, publicationrequest.ErrNotAllowed):
		httpshared.RespondErrorMessage(c, http.StatusForbidden, "not allowed to publish to this destination")
	default:
		publicationInternal(c, err)
	}
}

func publicationInternal(c *gin.Context, err error) {
	slog.ErrorContext(c.Request.Context(), "publication request failed", "err", err)
	httpshared.RespondErrorMessage(c, http.StatusInternalServerError, "publication unavailable")
}
