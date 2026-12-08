package handlers

import (
	"context"
	"errors"
	"log/slog"
	"net/http"

	"github.com/gin-gonic/gin"

	"github.com/lgldsilva/jackui/internal/handlers/httpshared"
	"github.com/lgldsilva/jackui/internal/publicationintent"
)

// PublicationSeeds turns "keep seeding from Drive" on and off for the
// caller's direct publications (publicationintent.Store). The seeding itself
// happens on the primary (publicationseed.Reconciler), so these routes work
// from either node.
type PublicationSeeds interface {
	RequestSeed(ctx context.Context, owner int64, id string) (publicationintent.Intent, error)
	StopSeed(ctx context.Context, owner int64, id string) (publicationintent.Intent, error)
}

func registerPublicationSeed(p *gin.RouterGroup, seeds PublicationSeeds, view func(publicationintent.Intent) publicationView) {
	p.POST("/intents/:id/seed", func(c *gin.Context) {
		in, err := seeds.RequestSeed(c.Request.Context(), c.GetInt64(publicationUserKey), c.Param("id"))
		respondSeed(c, in, err, view)
	})
	p.DELETE("/intents/:id/seed", func(c *gin.Context) {
		in, err := seeds.StopSeed(c.Request.Context(), c.GetInt64(publicationUserKey), c.Param("id"))
		respondSeed(c, in, err, view)
	})
}

func respondSeed(c *gin.Context, in publicationintent.Intent, err error, view func(publicationintent.Intent) publicationView) {
	switch {
	case errors.Is(err, publicationintent.ErrNotFound), errors.Is(err, publicationintent.ErrInvalid):
		httpshared.RespondErrorMessage(c, http.StatusNotFound, "publication not found")
	case errors.Is(err, publicationintent.ErrNotSwarmSource):
		httpshared.RespondErrorMessage(c, http.StatusConflict, "seeding from Drive is only available for direct publications")
	case errors.Is(err, publicationintent.ErrConflict):
		httpshared.RespondErrorMessage(c, http.StatusConflict, "the publication failed")
	case errors.Is(err, publicationintent.ErrNotSeedable):
		httpshared.RespondErrorMessage(c, http.StatusUnprocessableEntity, "this destination cannot be seeded from")
	case err != nil:
		publicationInternal(c, err)
	default:
		c.JSON(http.StatusOK, view(in))
	}
}

// requestSeedAfterPublish applies POST /direct's "seed": true. The
// publication exists either way; a destination that cannot be seeded from
// just leaves the request off (the view says so).
func requestSeedAfterPublish(c *gin.Context, seeds PublicationSeeds, in publicationintent.Intent) publicationintent.Intent {
	out, err := seeds.RequestSeed(c.Request.Context(), c.GetInt64(publicationUserKey), in.ID)
	if err == nil {
		return out
	}
	if !errors.Is(err, publicationintent.ErrNotSeedable) && !errors.Is(err, publicationintent.ErrNotSwarmSource) && !errors.Is(err, publicationintent.ErrConflict) {
		slog.WarnContext(c.Request.Context(), "publication: seed request after publish failed", "intent", in.ID, "err", err)
	}
	return in
}
