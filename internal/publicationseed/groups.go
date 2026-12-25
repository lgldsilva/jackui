package publicationseed

import (
	"cmp"
	"context"
	"log/slog"
	"slices"
	"strconv"
)

// candidateGroup is the pack identity of pending candidates: one torrent
// (by infohash), one owner, one destination mount.
type candidateGroup struct {
	key   string
	items []Candidate
}

// groupCandidates groups pending candidates by (infohash, owner, seed_path)
// preserving first-appearance order; each group is sorted by file index so
// rows are created in torrent order. Unparseable sources stay singletons
// (seed reports the invalid source).
func groupCandidates(pending []Candidate) [][]Candidate {
	var groups []*candidateGroup
	byKey := map[string]*candidateGroup{}
	for _, c := range pending {
		key := c.SourcePath + "\x00" + c.SeedPath
		if hash, _, err := parseSource(c.SourcePath); err == nil {
			key = hash.HexString() + "\x00" + c.SeedPath + "\x00" + strconv.FormatInt(c.OwnerID, 10)
		}
		key += "\x00" + c.AccountID + "\x00" + c.LogicalID
		g, seen := byKey[key]
		if !seen {
			g = &candidateGroup{key: key}
			byKey[key] = g
			groups = append(groups, g)
		}
		g.items = append(g.items, c)
	}
	out := make([][]Candidate, 0, len(groups))
	for _, g := range groups {
		sortByFileIndex(g.items)
		out = append(out, g.items)
	}
	return out
}

func sortByFileIndex(items []Candidate) {
	slices.SortStableFunc(items, func(a, b Candidate) int { return cmp.Compare(fileIndexOf(a), fileIndexOf(b)) })
}

func fileIndexOf(c Candidate) int {
	_, idx, err := parseSource(c.SourcePath)
	if err != nil {
		return 0
	}
	return idx
}

// completeGroup re-reads every pending candidate of a known multi-file pack
// the Pending batch cut short (a pack of more files than the batch, or one
// past its end), keeping the group's destination mount. Any failure keeps
// the group as it is (seedPack then reports it incomplete).
func (r *Reconciler) completeGroup(ctx context.Context, group []Candidate) []Candidate {
	hash, _, err := parseSource(group[0].SourcePath)
	if err != nil {
		return group
	}
	if shape, ok := r.shapeOf(hash); !ok || len(shape) < 2 || shape.whole(group) {
		return group
	}
	out, err := r.Intents.PendingTorrent(ctx, hash.HexString(), group[0])
	if err != nil {
		slog.Error("publicationseed: list a pack's pending seeds", "err", err)
		return group
	}
	if len(out) < len(group) {
		return group
	}
	sortByFileIndex(out)
	return out
}

// nextCursor advances the refused-candidate rotation: a full batch ending in
// a refused candidate resumes after it; a batch that is not full saw every
// candidate, so the next one starts over.
func nextCursor(pending []Candidate, cur string) string {
	if len(pending) < maxBatch {
		return ""
	}
	if last := pending[len(pending)-1]; last.SeedError != "" {
		return last.IntentID
	}
	return cur
}
