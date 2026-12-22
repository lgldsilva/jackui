package main

import (
	"context"

	"github.com/lgldsilva/jackui/internal/downloads"
	"github.com/lgldsilva/jackui/internal/handlers"
	"github.com/lgldsilva/jackui/internal/publicationintent"
)

// limitsArchive tells the downloads store when archiving a publication
// archived, or brought back, the row it seeds through: an archived owner no
// longer counts for the torrent's rate limits.
type limitsArchive struct {
	handlers.PublicationArchive
	rows *downloads.Store
}

func (a limitsArchive) Archive(ctx context.Context, owner int64, id string) (publicationintent.Intent, error) {
	in, err := a.PublicationArchive.Archive(ctx, owner, id)
	a.changed(ctx, owner, in)
	return in, err
}

func (a limitsArchive) Unarchive(ctx context.Context, owner int64, id string) (publicationintent.Intent, error) {
	in, err := a.PublicationArchive.Unarchive(ctx, owner, id)
	a.changed(ctx, owner, in)
	return in, err
}

func (a limitsArchive) changed(ctx context.Context, owner int64, in publicationintent.Intent) {
	if a.rows != nil && in.SeedDownloadID != nil {
		a.rows.RowLimitsChanged(ctx, int(owner), int(*in.SeedDownloadID))
	}
}
