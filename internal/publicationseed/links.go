package publicationseed

import (
	"context"
	"database/sql"
	"errors"
	"log/slog"

	"github.com/anacrolix/torrent/metainfo"

	"github.com/lgldsilva/jackui/internal/downloads"
)

// linkState is one link with the downloads row it points at (nil: gone).
type linkState struct {
	Link
	hash metainfo.Hash
	row  *downloads.Download
}

// reconcileLinks undoes the links whose request was withdrawn (stop the seed,
// remove its row) and forgets the requests whose row the user removed. A
// torrent another live link still seeds is never dropped.
func (r *Reconciler) reconcileLinks(ctx context.Context, links []Link) {
	states := make([]linkState, 0, len(links))
	live := map[metainfo.Hash]bool{}
	for _, l := range links {
		st, ok := r.loadLink(ctx, l)
		if !ok {
			continue
		}
		if st.Requested && st.row != nil {
			live[st.hash] = true
			r.Seeder.PinSeed(st.hash)
		}
		states = append(states, st)
	}
	for _, st := range states {
		switch {
		case !st.Requested:
			if st.row != nil && !r.release(ctx, st.OwnerID, st.row, st.hash, live[st.hash]) {
				continue // the row survived: keep the link and retry next tick
			}
			r.unlink(ctx, st.Link, false)
		case st.row == nil:
			r.unlink(ctx, st.Link, true)
		}
	}
}

// loadLink reads a link's downloads row; false when it cannot be decided now.
func (r *Reconciler) loadLink(ctx context.Context, l Link) (linkState, bool) {
	hash, _, err := parseSource(l.SourcePath)
	if err != nil {
		return linkState{}, false
	}
	row, err := r.Downloads.Get(ctx, int(l.OwnerID), int(l.DownloadID))
	if errors.Is(err, sql.ErrNoRows) {
		return linkState{Link: l, hash: hash}, true
	}
	if err != nil {
		slog.Error("publicationseed: read the seed row", "intent", l.IntentID, "err", err)
		return linkState{}, false
	}
	return linkState{Link: l, hash: hash, row: row}, true
}

// release stops seeding a row the reconciler created (kept seed): unpin and
// drop the torrent unless another link still seeds it, then remove the row.
// A row the user owned before is left alone, only unpinned. False when the
// row could not be removed.
func (r *Reconciler) release(ctx context.Context, owner int64, row *downloads.Download, hash metainfo.Hash, shared bool) bool {
	if !row.KeepSeeding {
		if !shared {
			r.Seeder.UnpinSeed(hash)
		}
		return true
	}
	if !shared {
		_ = r.Seeder.DropSeed(hash) // a refusal (viewer) still unpins; the idle GC reclaims it
	}
	if _, err := r.Downloads.DeleteScoped(ctx, int(owner), row.ID, false); err != nil {
		slog.Error("publicationseed: remove the seed row", "download", row.ID, "err", err)
		return false
	}
	return true
}

func (r *Reconciler) unlink(ctx context.Context, l Link, clearRequest bool) {
	if err := r.Intents.Unlink(ctx, l.IntentID, l.DownloadID, clearRequest); err != nil {
		slog.Error("publicationseed: unlink the seed", "intent", l.IntentID, "err", err)
	}
}
