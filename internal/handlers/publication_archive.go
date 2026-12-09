package handlers

import (
	"context"
	"errors"
	"net/http"

	"github.com/gin-gonic/gin"

	"github.com/lgldsilva/jackui/internal/handlers/httpshared"
	"github.com/lgldsilva/jackui/internal/publicationintent"
)

// PublicationArchive archives and unarchives the caller's publications
// (publicationintent.Store). Archiving hides the card from the normal
// Downloads tabs and parks its Drive seed (the primary's reconciler stops
// it); unarchiving resumes it. The state, revision and lease are never
// touched, so it works in any state and from either node.
type PublicationArchive interface {
	Archive(ctx context.Context, owner int64, id string) (publicationintent.Intent, error)
	Unarchive(ctx context.Context, owner int64, id string) (publicationintent.Intent, error)
}

func registerPublicationArchive(p *gin.RouterGroup, archive PublicationArchive, view func(publicationintent.Intent) publicationView) {
	p.PUT("/intents/:id/archive", func(c *gin.Context) {
		in, err := archive.Archive(c.Request.Context(), c.GetInt64(publicationUserKey), c.Param("id"))
		respondArchive(c, in, err, view)
	})
	p.DELETE("/intents/:id/archive", func(c *gin.Context) {
		in, err := archive.Unarchive(c.Request.Context(), c.GetInt64(publicationUserKey), c.Param("id"))
		respondArchive(c, in, err, view)
	})
}

func respondArchive(c *gin.Context, in publicationintent.Intent, err error, view func(publicationintent.Intent) publicationView) {
	switch {
	case err == nil:
		c.JSON(http.StatusOK, view(in))
	case errors.Is(err, publicationintent.ErrNotFound), errors.Is(err, publicationintent.ErrInvalid):
		httpshared.RespondErrorMessageFields(c, http.StatusNotFound, "publication not found", gin.H{httpshared.CodeField: "not_found"})
	default:
		publicationInternal(c, err)
	}
}
