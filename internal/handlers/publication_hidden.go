package handlers

import (
	"context"
	"slices"

	"github.com/gin-gonic/gin"

	"github.com/lgldsilva/jackui/internal/publicationintent"
)

// PublicationCurtain is what tells which Drive publications sit behind the
// hidden curtain, judged as the file manager does (managerCurtain).
type PublicationCurtain struct {
	// Hidden assembles the caller's curtain (nil: nothing is ever hidden).
	Hidden       func(*gin.Context, int) hiddenDownloadFilter
	Downloads    ManagerDownloadRows
	Intents      PublicationIdentities
	Destinations ManagerDriveDestinations
	Known        ManagerKnownTorrents
}

// PublicationIdentities lists what an owner's publications are, of one torrent
// or of all (publicationintent.Store).
type PublicationIdentities interface {
	OwnerIdentities(ctx context.Context, owner int64, infoHash string) ([]publicationintent.Intent, error)
}

// hiddenIntents names the caller's publications to leave out of a listing, of
// one torrent or of all (infoHash ""). The listing's own query leaves them out,
// so its counts, sums and pages do not tell about them either. An error means it
// cannot be told: the listing must fail, not show them.
func (p PublicationCurtain) hiddenIntents(c *gin.Context, infoHash string) ([]string, error) {
	if p.Hidden == nil || p.Intents == nil {
		return nil, nil
	}
	ctx, owner := c.Request.Context(), c.GetInt64(publicationUserKey)
	filter := p.Hidden(c, int(owner))
	if filter.empty() {
		return nil, nil
	}
	intents, err := p.Intents.OwnerIdentities(ctx, owner, infoHash)
	if err != nil || len(intents) == 0 {
		return nil, err
	}
	curtain, err := newManagerCurtain(ctx, filter, p.Destinations, p.Known)
	if err != nil {
		return nil, err
	}
	if err := curtain.seeDownloads(ctx, p.Downloads, int(owner)); err != nil {
		return nil, err
	}
	var hidden []string
	for part := range slices.Chunk(intents, managerIntentsPageSize) {
		if err := curtain.learn(ctx, part); err != nil {
			return nil, err
		}
		for _, in := range part {
			if curtain.hidesIntent(in) {
				hidden = append(hidden, in.ID)
			}
		}
	}
	return hidden, nil
}

// seeDownloads shows the curtain every download row of the user, which
// hidesIntent needs.
func (m *managerCurtain) seeDownloads(ctx context.Context, src ManagerDownloadRows, userID int) error {
	if src == nil {
		return nil
	}
	var after int64
	for {
		page, err := src.OwnerRowsAfter(ctx, userID, after, managerDownloadsPageSize)
		if err != nil {
			return err
		}
		prev := after
		for _, d := range page {
			after = int64(d.ID)
			m.hidesRow(d)
		}
		if len(page) < managerDownloadsPageSize {
			return nil
		}
		if after <= prev {
			return errManagerPagingStuck
		}
	}
}
