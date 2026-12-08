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

// seedRefusals maps the seed errors to a status, a message and a stable
// error code (the JSON envelope's "code") the UI can branch on.
var seedRefusals = []struct {
	err     error
	status  int
	message string
	code    string
}{
	{publicationintent.ErrNotFound, http.StatusNotFound, "publication not found", "not_found"},
	{publicationintent.ErrInvalid, http.StatusNotFound, "publication not found", "not_found"},
	{publicationintent.ErrNotSwarmSource, http.StatusConflict, "seeding from Drive is only available for direct publications", "not_direct_publication"},
	{publicationintent.ErrConflict, http.StatusConflict, "the publication failed", "publication_failed"},
	{publicationintent.ErrLeaseLost, http.StatusConflict, "the publication is busy; retry", "publication_busy"},
	{publicationintent.ErrNotSeedable, http.StatusUnprocessableEntity, "this destination cannot be seeded from", "destination_not_seedable"},
	{publicationintent.ErrSeedNotGranted, http.StatusForbidden, "not allowed to publish to this destination", "not_granted"},
}

func respondSeed(c *gin.Context, in publicationintent.Intent, err error, view func(publicationintent.Intent) publicationView) {
	if err == nil {
		c.JSON(http.StatusOK, view(in))
		return
	}
	for _, r := range seedRefusals {
		if errors.Is(err, r.err) {
			httpshared.RespondErrorMessageFields(c, r.status, r.message, gin.H{httpshared.CodeField: r.code})
			return
		}
	}
	publicationInternal(c, err)
}

// requestSeedAfterPublish applies POST /direct's "seed": true. The
// publication exists either way; a destination that cannot be seeded from
// just leaves the request off (the view says so).
func requestSeedAfterPublish(c *gin.Context, seeds PublicationSeeds, in publicationintent.Intent) publicationintent.Intent {
	out, err := seeds.RequestSeed(c.Request.Context(), c.GetInt64(publicationUserKey), in.ID)
	if err == nil {
		return out
	}
	if !errors.Is(err, publicationintent.ErrNotSeedable) && !errors.Is(err, publicationintent.ErrNotSwarmSource) &&
		!errors.Is(err, publicationintent.ErrConflict) && !errors.Is(err, publicationintent.ErrSeedNotGranted) {
		slog.WarnContext(c.Request.Context(), "publication: seed request after publish failed", "intent", in.ID, "err", err)
	}
	return in
}
