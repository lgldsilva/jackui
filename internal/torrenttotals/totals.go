package torrenttotals

import (
	"context"
	"time"

	"github.com/lgldsilva/jackui/internal/streamer"
)

// Live is the current reading of a loaded torrent; the zero value is a torrent
// this node does not have loaded.
type Live struct {
	Handle   Handle
	Counters streamer.TransferCounters
}

// Totals returns the totals of the asked torrents: what every node wrote plus
// what this one measured and has not written yet. One query, whatever the
// number of torrents; one never measured is absent.
//
// The memory is read after the database, so a write finishing in between makes
// one answer miss those bytes rather than count them twice.
func (r *Recorder) Totals(ctx context.Context, live map[string]Live) (map[string]Totals, error) {
	hashes := make([]string, 0, len(live))
	for h := range live {
		hashes = append(hashes, h)
	}
	out, err := r.store.Get(ctx, hashes)
	if err != nil {
		return nil, err
	}
	now := r.now()
	r.mu.Lock()
	defer r.mu.Unlock()
	for h, l := range live {
		t := r.torrents[h]
		if t == nil || t.since.IsZero() {
			continue
		}
		d, _ := t.delta(h)
		tot, stored := out[h]
		if !stored {
			tot.CountedSince = d.Since
		}
		tot.add(d)
		if l.Handle != nil && l.Handle == t.handle {
			tot.addLive(l.Counters, t.last, now)
		}
		out[h] = tot
	}
	return out, nil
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
