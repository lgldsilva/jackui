package publicationseed

import (
	"context"
	"slices"

	"github.com/anacrolix/torrent/metainfo"
)

// A linked multi-file pack must stay WHOLE (#356). The link-time gate
// (seedPack) only admits a pack once every file is verified, but a file can
// leave afterwards: its request withdrawn, its row removed or stopped. The
// siblings alone are a partial pack — a boundary piece would verify against
// the cache copy of the missing file after the next activation, and the lone
// file re-requested later could never re-link (its siblings are linked, not
// pending). So the siblings are undone too: their links cleared (requests
// KEPT, waiting as pending with errPackIncomplete) and their rows removed —
// the torrent stopped unless someone else's whole pack still seeds it. The
// pack re-links as one once every file is requested and verified again.
//
// An ARCHIVED file does not break its pack: archive never removes anything,
// so the whole pack is parked (stopped, every row and link kept) until the
// file is unarchived.

// packKey identifies one owner's pack of one torrent on one destination: a
// pack linked whole on one destination never hides a partial link of the
// same pack on another (their shared rows are kept by release's lv.rows).
type packKey struct {
	hash  metainfo.Hash
	owner int64
	dest  string
}

func keyOf(st linkState) packKey { return packKey{st.hash, st.OwnerID, st.Destination} }

// packState is what one owner's links of one pack hold.
type packState struct {
	covered []bool // file index -> some link still holds it (or it is empty)
	dormant bool   // a link of the pack is archived
}

// seeding is a link that would be kept seeding if its pack were whole.
func seeding(st linkState) bool {
	return st.Requested && st.row != nil && st.row.SeedStoppedAt == nil && !st.dormant()
}

// covers: the link still holds its file. A row that read as gone counts until
// forget re-reads it (a transient miss must not tear down a whole pack); an
// archived row is kept, so it holds its file too.
func covers(st linkState) bool {
	return seeding(st) || (st.Requested && (st.row == nil || st.dormant()))
}

// markBrokenPacks flags the seeding links of every multi-file pack (per
// owner): brokenPack when the pack's links no longer cover every file with content,
// packDormant when the pack is whole but one of its files is archived. A
// torrent whose metainfo this node does not hold is never judged.
func (r *Reconciler) markBrokenPacks(ctx context.Context, states []linkState) {
	packs := r.packStates(ctx, states)
	for i := range states {
		p := packs[keyOf(states[i])]
		if p == nil || !seeding(states[i]) {
			continue
		}
		if !allTrue(p.covered) {
			states[i].brokenPack = true
		} else if p.dormant {
			states[i].packDormant = true
		}
	}
}

func (r *Reconciler) packStates(ctx context.Context, states []linkState) map[packKey]*packState {
	shapes := map[metainfo.Hash]packShape{}
	packs := map[packKey]*packState{}
	for _, st := range states {
		if !covers(st) {
			continue
		}
		shape := r.linkedShape(ctx, st.hash, shapes)
		if shape == nil {
			continue
		}
		k := keyOf(st)
		p := packs[k]
		if p == nil {
			p = &packState{covered: shape.covered()}
			packs[k] = p
		}
		if _, idx, err := parseSource(st.SourcePath); err == nil && shape.has(idx) {
			p.covered[idx] = true
		}
		p.dormant = p.dormant || st.dormant()
	}
	return packs
}

// linkedShape is the cached shape of a multi-file torrent, nil for a
// single-file or unknown one (memoized per tick). An unknown torrent's
// metainfo is fetched in the background (a wiped stream dir, a new primary),
// so its pack is judged once it is back.
func (r *Reconciler) linkedShape(ctx context.Context, h metainfo.Hash, memo map[metainfo.Hash]packShape) packShape {
	if s, seen := memo[h]; seen {
		return s
	}
	s, ok := r.shapeOf(h)
	if !ok {
		r.resolveLater(ctx, h)
	}
	if !ok || len(s) < 2 {
		s = nil
	}
	memo[h] = s
	return s
}

// breakPack undoes one link of a pack that is no longer whole. The link is
// cleared FIRST, so a crash or a failed write never leaves it pointing at a
// removed row (which would forget the request); the row is then removed once
// (rows shared by two destinations' links too) — a row that survives is
// unreferenced and the orphan sweep removes it.
func (r *Reconciler) breakPack(ctx context.Context, st linkState, lv live, released map[int64]bool) {
	if !r.unlink(ctx, st.Link) {
		return // retried next tick
	}
	r.setError(ctx, st.IntentID, st.SeedError, errPackIncomplete.Error())
	if released[st.DownloadID] {
		return
	}
	released[st.DownloadID] = true
	r.release(ctx, st, lv)
}

// markStoppingRows gives every link the rows of its torrent that are not
// kept seeding this tick, whoever owns them (links being undone, stopped,
// parked or broken): stopping the torrent ignores them, so two owners'
// parked packs (one archived row each) still stop it.
func markStoppingRows(states []linkState, lv live) {
	stopping := map[metainfo.Hash][]int64{}
	for _, st := range states {
		if st.row == nil || lv.wanted(st) {
			continue
		}
		if id := int64(st.row.ID); !slices.Contains(stopping[st.hash], id) {
			stopping[st.hash] = append(stopping[st.hash], id)
		}
	}
	for i := range states {
		states[i].stoppingRows = stopping[states[i].hash]
	}
}
