package transmissionrpc

import (
	"fmt"
	"math"
	"strings"
	"time"

	"github.com/lgldsilva/jackui/internal/downloads"
)

const (
	infoHashLen = 40
	// recentWindow is how far back Transmission's "recently-active" looks.
	recentWindow = time.Minute
)

// idSet is the "ids" argument: a numeric id, an info hash, a list mixing
// both, or the string "recently-active". Only an absent argument selects
// everything; an element that is none of those selects nothing.
type idSet struct {
	given  bool
	recent bool
	rows   map[int]bool
	hashes map[string]bool // lower-case
}

func parseIDs(raw interface{}) idSet {
	ids := idSet{given: raw != nil, rows: map[int]bool{}, hashes: map[string]bool{}}
	list, ok := raw.([]interface{})
	if !ok {
		list = []interface{}{raw}
		// JSON-RPC 2.0 clients spell the keyword in snake_case.
		ids.recent = raw == "recently-active" || raw == "recently_active"
	}
	for _, e := range list {
		switch v := e.(type) {
		case float64:
			if v == math.Trunc(v) && v > 0 && v <= math.MaxInt32 {
				ids.rows[int(v)] = true
			}
		case string:
			if len(v) == infoHashLen && validHexHash(v) != "" {
				ids.hashes[strings.ToLower(v)] = true
			}
		}
	}
	return ids
}

// explicit reports whether ids names torrents, as opposed to "all" or
// "recently-active": what a method that destroys or relocates data requires.
func (ids idSet) explicit() bool { return ids.given && !ids.recent }

// selectRows returns the rows ids names within the caller's scope.
func (h *Handler) selectRows(ids idSet, ident rpcIdentity) ([]downloads.Download, error) {
	all, err := h.store.ListAll(rpcCtx())
	if err != nil {
		return nil, fmt.Errorf(errListDownloads, err)
	}
	return h.pickRows(all, ids, ident), nil
}

func (h *Handler) pickRows(all []downloads.Download, ids idSet, ident rpcIdentity) []downloads.Download {
	rows := scopeRowsForCaller(all, ident)
	if !ids.given {
		return rows
	}
	now := time.Now()
	out := make([]downloads.Download, 0, len(ids.rows))
	for _, d := range rows {
		if ids.rows[d.ID] || ids.namesHashOf(d, ident) || (ids.recent && h.recentlyActive(d, now)) {
			out = append(out, d)
		}
	}
	return out
}

// removable narrows rows ids selected to what torrent-remove may take. A hash
// does not say whose download an *arr means, so it takes only rows added through
// this RPC, and none somebody archived or keeps seeding; when nothing is left (a
// repeated call) nothing happens. A number names its row whatever it is.
func (ids idSet) removable(rows []downloads.Download) map[int]bool {
	out := make(map[int]bool, len(rows))
	for _, d := range rows {
		byHash := d.Source == downloads.SourceArr && !d.Archived() && !d.KeepSeeding && !d.SeedAfter
		out[d.ID] = byHash || ids.rows[d.ID]
	}
	return out
}

// namesHashOf matches every row the caller owns of a torrent named by hash. A
// hash is ambiguous across users, so an admin's means the admin's own rows
// (another user's take the numeric id); with auth off (user 0) one operator
// owns everything.
func (ids idSet) namesHashOf(d downloads.Download, ident rpcIdentity) bool {
	return ids.hashes[strings.ToLower(d.InfoHash)] && (ident.userID == 0 || d.UserID == ident.userID)
}

// recentlyActive: transferring now, or changed within the window as far as the
// row records when (a pause or a failure leaves no time behind).
func (h *Handler) recentlyActive(d downloads.Download, now time.Time) bool {
	if d.Status == downloads.StatusDownloading || d.Status == downloads.StatusMoving {
		return true
	}
	for _, at := range []*time.Time{&d.CreatedAt, d.QueuedSince, d.StartedAt, d.CompletedAt, d.SeedStoppedAt, d.ArchivedAt} {
		if at != nil && now.Sub(*at) < recentWindow {
			return true
		}
	}
	hh, err := hashFromDownload(d)
	if h.streamer == nil || err != nil {
		return false
	}
	down, up, _, _, live := h.streamer.LiveStats(hh)
	return live && down+up > 0
}
