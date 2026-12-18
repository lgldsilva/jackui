package handlers

import (
	"context"
	"errors"
	"net/http"

	"github.com/gin-gonic/gin"
	"github.com/lgldsilva/jackui/internal/handlers/httpshared"
	"github.com/lgldsilva/jackui/internal/publicationintent"
)

type packSeeds interface {
	SetPackSeed(context.Context, int64, publicationintent.PackKey, bool) (int64, error)
}

func registerPackSeed(p *gin.RouterGroup, seeds packSeeds) {
	handle := func(c *gin.Context) {
		var body struct {
			Account string `json:"accountId"`
			Logical string `json:"logicalId"`
		}
		if c.ShouldBindJSON(&body) != nil {
			httpshared.RespondErrorMessage(c, http.StatusBadRequest, errInvalidPack)
			return
		}
		key := publicationintent.PackKey{InfoHash: c.Param("hash"), AccountID: body.Account, LogicalID: body.Logical}
		n, err := seeds.SetPackSeed(c.Request.Context(), c.GetInt64(publicationUserKey), key, c.Request.Method == http.MethodPost)
		switch {
		case errors.Is(err, publicationintent.ErrInvalid):
			httpshared.RespondErrorMessage(c, http.StatusBadRequest, errInvalidPack)
		case err != nil:
			respondSeed(c, publicationintent.Intent{}, err, nil)
		default:
			c.JSON(http.StatusOK, gin.H{"changed": n})
		}
	}
	p.POST("/packs/:hash/seed", handle)
	p.DELETE("/packs/:hash/seed", handle)
}
