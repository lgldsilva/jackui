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
	Hidden       func(*gin.Context, int) (hiddenDownloadFilter, error)
	Downloads    ManagerDownloadRows
	Intents      PublicationIdentities
	Destinations ManagerDriveDestinations
	Known        ManagerKnownTorrents
	// On a node that cannot judge by itself (an edge: the hidden folders, the
	// downloads and the torrents' records are the primary's), Relay answers the
	// listings of a caller with anything hidden, which HidesAny tells. Nil Relay:
	// judged here.
	Relay    gin.HandlerFunc
	HidesAny func(*gin.Context, int) (bool, error)
}

// judge guards a listing: relayed when this node cannot tell what is hidden, or
// whether anything is.
func (p PublicationCurtain) judge(c *gin.Context) {
	if p.Relay == nil {
		return
	}
	if hides, err := p.HidesAny(c, int(c.GetInt64(publicationUserKey))); hides || err != nil {
		p.Relay(c)
		c.Abort()
	}
}

// PublicationIdentities lists what an owner's publications are, of one torrent
// or of all (publicationintent.Store).
type PublicationIdentities interface {
	OwnerIdentities(ctx context.Context, owner int64, infoHash string) ([]publicationintent.Intent, error)
}

// visibleIntents names the caller's publications a listing may show, of one
// torrent or of all (infoHash ""); nil, unlike an empty list, means every one.
// The listing's own query is held to them, so its counts, sums and pages do not
// tell about the others, nor about one created since. An error means it cannot
// be told: the listing must fail, not show them.
func (p PublicationCurtain) visibleIntents(c *gin.Context, infoHash string) ([]string, error) {
	if p.Hidden == nil || p.Intents == nil {
		return nil, nil
	}
	ctx, owner := c.Request.Context(), c.GetInt64(publicationUserKey)
	filter, err := p.Hidden(c, int(owner))
	if err != nil || filter.empty() {
		return nil, err
	}
	intents, err := p.Intents.OwnerIdentities(ctx, owner, infoHash)
	if err != nil {
		return nil, err
	}
	visible := make([]string, 0, len(intents))
	if len(intents) == 0 {
		return visible, nil
	}
	curtain, err := newManagerCurtain(ctx, filter, p.Destinations, p.Known)
	if err != nil {
		return nil, err
	}
	if err := curtain.seeDownloads(ctx, p.Downloads, int(owner)); err != nil {
		return nil, err
	}
	if err := curtain.learnAll(ctx, intents); err != nil {
		return nil, err
	}
	for _, in := range intents {
		if !curtain.hidesIntent(in) {
			visible = append(visible, in.ID)
		}
	}
	return visible, nil
}

// learnAll is learn for all of the owner's publications, a page at a time.
func (m *managerCurtain) learnAll(ctx context.Context, intents []publicationintent.Intent) error {
	for part := range slices.Chunk(intents, managerIntentsPageSize) {
		if err := m.learn(ctx, part); err != nil {
			return err
		}
	}
	return nil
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
