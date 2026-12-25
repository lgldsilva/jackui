package handlers

import (
	"errors"
	"log/slog"
	"net/http"
	"strconv"

	"github.com/gin-gonic/gin"

	"github.com/lgldsilva/jackui/internal/handlers/httpshared"
	"github.com/lgldsilva/jackui/internal/publicationdrive"
)

// RegisterPublicationAdmin mounts the administration of Drive publication
// destinations and grants on g. The caller must have put g behind admin
// authentication: these routes decide who may publish where.
//
//	GET    /publication/drive/destinations
//	POST   /publication/drive/destinations                    {accountId, logicalId, folderId, driveId, enabled, seedPath, encrypted, perUser}
//	PATCH  /publication/drive/destinations/:account/:logical  {enabled?, seedPath?, perUser?}
//	DELETE /publication/drive/destinations/:account/:logical
//	GET    /publication/drive/grants
//	POST   /publication/drive/grants                          {userId, accountId, logicalId}
//	DELETE /publication/drive/grants/:user/:account/:logical
func RegisterPublicationAdmin(g *gin.RouterGroup, reg *publicationdrive.Registry) {
	d := g.Group("/publication/drive")
	d.GET("/destinations", publicationDestinationsList(reg))
	d.POST("/destinations", publicationDestinationCreate(reg))
	d.PATCH("/destinations/:account/:logical", publicationDestinationEnable(reg))
	d.DELETE("/destinations/:account/:logical", publicationDestinationDelete(reg))
	d.GET("/grants", publicationGrantsList(reg))
	d.POST("/grants", publicationGrantCreate(reg))
	d.DELETE("/grants/:user/:account/:logical", publicationGrantDelete(reg))
}

// respondRegistry maps a registry error to a status. Unexpected errors are
// logged and answered generically: database detail never reaches the client.
func respondRegistry(c *gin.Context, err error, ok int) {
	switch {
	case err == nil:
		c.Status(ok)
	case errors.Is(err, publicationdrive.ErrRegistryInvalid):
		httpshared.RespondErrorMessage(c, http.StatusBadRequest, "invalid destination or grant")
	case errors.Is(err, publicationdrive.ErrRegistryExists):
		httpshared.RespondErrorMessage(c, http.StatusConflict, "already exists")
	case errors.Is(err, publicationdrive.ErrRegistryInUse):
		httpshared.RespondErrorMessage(c, http.StatusConflict, "an encrypted destination needs a logical id with no earlier uploads")
	case errors.Is(err, publicationdrive.ErrRegistryPrivate):
		httpshared.RespondErrorMessage(c, http.StatusConflict, "a private destination needs a folder of its own and no earlier publications")
	case errors.Is(err, publicationdrive.ErrRegistryNotFound):
		httpshared.RespondErrorMessage(c, http.StatusNotFound, "destination or user not found")
	default:
		slog.ErrorContext(c.Request.Context(), "publication registry failed", "err", err)
		httpshared.RespondErrorMessage(c, http.StatusInternalServerError, "publication registry unavailable")
	}
}

func publicationDestinationsList(reg *publicationdrive.Registry) gin.HandlerFunc {
	return func(c *gin.Context) {
		list, err := reg.Destinations(c.Request.Context())
		if err != nil {
			respondRegistry(c, err, 0)
			return
		}
		c.JSON(http.StatusOK, list)
	}
}

func publicationDestinationCreate(reg *publicationdrive.Registry) gin.HandlerFunc {
	return func(c *gin.Context) {
		var d publicationdrive.Destination
		if err := c.ShouldBindJSON(&d); err != nil {
			respondRegistry(c, publicationdrive.ErrRegistryInvalid, 0)
			return
		}
		respondRegistry(c, reg.CreateDestination(c.Request.Context(), d), http.StatusCreated)
	}
}

// publicationDestinationEnable changes a destination's enabled flag and/or
// its seed path (where its folder is mounted on the primary; "" clears it).
func publicationDestinationEnable(reg *publicationdrive.Registry) gin.HandlerFunc {
	return func(c *gin.Context) {
		var req struct {
			Enabled  *bool   `json:"enabled"`
			SeedPath *string `json:"seedPath"`
			PerUser  *bool   `json:"perUser"`
		}
		if err := c.ShouldBindJSON(&req); err != nil || (req.Enabled == nil && req.SeedPath == nil && req.PerUser == nil) {
			respondRegistry(c, publicationdrive.ErrRegistryInvalid, 0)
			return
		}
		ctx, account, logical := c.Request.Context(), c.Param("account"), c.Param("logical")
		var err error
		if req.SeedPath != nil {
			err = reg.SetDestinationSeedPath(ctx, account, logical, *req.SeedPath)
		}
		if err == nil && req.PerUser != nil {
			err = reg.SetDestinationPerUser(ctx, account, logical, *req.PerUser)
		}
		if err == nil && req.Enabled != nil {
			err = reg.SetDestinationEnabled(ctx, account, logical, *req.Enabled)
		}
		respondRegistry(c, err, http.StatusNoContent)
	}
}

func publicationDestinationDelete(reg *publicationdrive.Registry) gin.HandlerFunc {
	return func(c *gin.Context) {
		respondRegistry(c, reg.DeleteDestination(c.Request.Context(), c.Param("account"), c.Param("logical")), http.StatusNoContent)
	}
}

func publicationGrantsList(reg *publicationdrive.Registry) gin.HandlerFunc {
	return func(c *gin.Context) {
		list, err := reg.Grants(c.Request.Context())
		if err != nil {
			respondRegistry(c, err, 0)
			return
		}
		c.JSON(http.StatusOK, list)
	}
}

func publicationGrantCreate(reg *publicationdrive.Registry) gin.HandlerFunc {
	return func(c *gin.Context) {
		var req struct {
			UserID    int64  `json:"userId"`
			AccountID string `json:"accountId"`
			LogicalID string `json:"logicalId"`
		}
		if err := c.ShouldBindJSON(&req); err != nil {
			respondRegistry(c, publicationdrive.ErrRegistryInvalid, 0)
			return
		}
		respondRegistry(c, reg.Grant(c.Request.Context(), req.UserID, req.AccountID, req.LogicalID), http.StatusCreated)
	}
}

func publicationGrantDelete(reg *publicationdrive.Registry) gin.HandlerFunc {
	return func(c *gin.Context) {
		user, err := strconv.ParseInt(c.Param("user"), 10, 64)
		if err != nil {
			respondRegistry(c, publicationdrive.ErrRegistryInvalid, 0)
			return
		}
		respondRegistry(c, reg.Revoke(c.Request.Context(), user, c.Param("account"), c.Param("logical")), http.StatusNoContent)
	}
}
