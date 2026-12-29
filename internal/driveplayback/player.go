package driveplayback

import (
	"context"

	"github.com/anacrolix/torrent/metainfo"
)

// Allowed judges a playback that is not a request of the player's (a TV) by the
// rule of Middleware. onDisk asks, on the primary, for the file of a finished
// download of the user's own: opening the content needs it, watching over an
// open one does not. An error means nobody could tell.
func (g *Guard) Allowed(ctx context.Context, user int, hash metainfo.Hash, file int, onDisk bool) (bool, error) {
	t := target{hash: hash, file: file}
	copies, err := g.copiesOf(ctx, t)
	if err != nil || len(copies) == 0 {
		return err == nil, err
	}
	ok, err := g.allowed(ctx, question{user: user, target: t, copies: copies}, onDisk && !g.Edge)
	if ok {
		// A copy that goes away does not free what is being played from it.
		g.recent.renew(t)
	}
	return ok, err
}
