package torrenttotals

import (
	"context"
	"maps"
	"slices"
	"time"

	"github.com/lgldsilva/jackui/internal/streamer"
)

// Live is the current reading of a loaded torrent; the zero value is a torrent
// this node does not have loaded.
type Live struct {
	Handle   Handle
	Counters streamer.TransferCounters
}

// Totals returns the totals asked for: what every node wrote plus what this one
// measured and has not written yet. One query per snapshot, regardless of torrent count.
// Absent: a torrent never measured, and one whose totals began before that
// user's own first download of it, as they tell what others did with it.
//
// A commit can already be visible to Get while its delta is still in memory.
// Wait for that flush, and retry if another started during the query.
func (r *Recorder) Totals(ctx context.Context, live map[Asked]Live) (map[Asked]Totals, error) {
	asked := slices.Collect(maps.Keys(live))
	for {
		r.mu.Lock()
		done := r.flushDone
		r.mu.Unlock()
		if done != nil {
			select {
			case <-ctx.Done():
				return nil, ctx.Err()
			case <-done:
			}
		}
		stored, err := r.store.Get(ctx, asked)
		if err != nil {
			return nil, err
		}
		r.mu.Lock()
		if done == r.flushDone {
			defer r.mu.Unlock()
			return r.totalsLocked(live, stored), nil
		}
		r.mu.Unlock()
	}
}

func (r *Recorder) totalsLocked(live map[Asked]Live, stored map[Asked]Stored) map[Asked]Totals {
	now := r.now()
	out := make(map[Asked]Totals, len(stored))
	for a, s := range stored {
		tot, known := s.Totals, s.Written
		// What was measured under rows deleted since is nobody's.
		if t := r.torrents[a.InfoHash]; t != nil && !t.since.IsZero() && !t.row.Since.Before(s.Oldest) {
			tot.addUnwritten(*t, live[a], known, now)
			known = true
		}
		if known && !tot.CountedSince.Before(s.First) {
			out[a] = tot
		}
	}
	return out
}

// addUnwritten adds what t, a copy, measured and what l moved since. The first
// time counts from t's beginning unless some totals are known already.
func (t *Totals) addUnwritten(m tracked, l Live, known bool, now time.Time) {
	m.measureTrail()
	d, _ := m.delta("")
	if !known || d.Since.Before(t.CountedSince) {
		t.CountedSince = d.Since
	}
	t.add(d)
	if l.Handle != nil && l.Handle == m.handle {
		t.addLive(l.Counters, m.last, m.dbTime(now))
	}
}

func (t *Totals) add(d Delta) {
	t.Downloaded += d.Downloaded
	t.Uploaded += d.Uploaded
	t.ActiveSeconds += d.ActiveSeconds
	t.SeedingSeconds += d.SeedingSeconds
	t.LastActivityAt = later(t.LastActivityAt, d.LastActivityAt)
	t.SeenCompleteAt = later(t.SeenCompleteAt, d.SeenCompleteAt)
}

// addLive adds what moved since the last sample, so that the total never lags
// behind the session counter shown next to it.
func (t *Totals) addLive(c, sampled streamer.TransferCounters, now time.Time) {
	down, up := max(c.Downloaded-sampled.Downloaded, 0), max(c.Uploaded-sampled.Uploaded, 0)
	t.Downloaded += down
	t.Uploaded += up
	if down > 0 || up > 0 {
		t.LastActivityAt = &now
	}
}

func later(a *time.Time, b time.Time) *time.Time {
	if b.IsZero() || (a != nil && a.After(b)) {
		return a
	}
	return &b
}
