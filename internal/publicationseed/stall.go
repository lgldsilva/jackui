package publicationseed

import (
	"context"
	"fmt"
	"log/slog"
	"strings"
	"time"

	"github.com/anacrolix/torrent/metainfo"
)

const (
	// DefaultStallAfter is how long a requested seed may stay stopped before
	// its owner is told; DefaultStallRepeat spaces the reminders.
	DefaultStallAfter  = 3 * time.Hour
	DefaultStallRepeat = 24 * time.Hour
	stallCheckEvery    = 10 * time.Minute
	// stallNotifyTimeout bounds a check: it runs under the reconcile lock.
	stallNotifyTimeout = 30 * time.Second
	stallURL           = "/downloads"
)

// Stalled is one torrent its owner asked to seed from Drive that seeds
// nothing: its files are on Drive, none is archived or still uploading, and
// the reconciler recorded why.
type Stalled struct {
	OwnerID              int64
	InfoHash             string
	AccountID, LogicalID string
	Name                 string
	Reason               string
	// Domains are the tracker hosts the owner's magnet named, for a torrent
	// whose metadata this node does not have.
	Domains []string
}

func (s Stalled) key() string {
	return strings.Join([]string{fmt.Sprint(s.OwnerID), s.InfoHash, s.AccountID, s.LogicalID}, "\x00")
}

// title names the torrent, never the reason: it identifies the alert, and a
// reason that changes must not send another one the same day.
func (s Stalled) title() string {
	tag := "[" + s.InfoHash[:min(8, len(s.InfoHash))] + "]"
	if strings.Contains(s.Name, tag) {
		return "Not seeding: " + s.Name
	}
	return "Not seeding: " + s.Name + " " + tag
}

// StallNotifier is the user's notification feed (push.Sender).
type StallNotifier interface {
	// NotifiedSince: the user already got a notification with this title.
	NotifiedSince(ctx context.Context, userID int, title string, since time.Time) (bool, error)
	NotifyUserAt(ctx context.Context, userID int, title, body, url string) error
}

// StallWatch warns the owner of a torrent of a tracker with a seeding rule
// (seed_trackers) when its seed from Drive has been stopped for hours: the
// tracker's clock keeps running. How long is counted in memory, from the first
// check that saw the stall, so a restart starts over; the feed itself keeps a
// restart from repeating an alert.
type StallWatch struct {
	List   func(ctx context.Context) ([]Stalled, error)
	Notify StallNotifier
	// HostsMatch tells whether any host belongs to a seed tracker.
	HostsMatch func(hosts []string) bool
	// After and Repeat default to DefaultStallAfter and DefaultStallRepeat.
	After, Repeat time.Duration

	// Only the ticking goroutine touches these.
	since map[string]time.Time
	next  time.Time
}

// check looks for stalled seeds, at most once per stallCheckEvery.
func (w *StallWatch) check(ctx context.Context, now time.Time, matches func(metainfo.Hash) bool) {
	if now.Before(w.next) {
		return
	}
	w.next = now.Add(stallCheckEvery)
	ctx, cancel := context.WithTimeout(ctx, stallNotifyTimeout)
	defer cancel()
	list, err := w.List(ctx)
	if err != nil {
		slog.Error("publicationseed: list stalled seeds", "err", err)
		return // unknown is not recovered: the clocks go on
	}
	seen := make(map[string]time.Time, len(list))
	for _, s := range list {
		if !w.ruled(s, matches) {
			continue
		}
		first, ok := w.since[s.key()]
		if !ok {
			first = now
		}
		seen[s.key()] = first
		if now.Sub(first) >= orDefault(w.After, DefaultStallAfter) {
			w.tell(ctx, now, s)
		}
	}
	w.since = seen
}

// ruled: the torrent belongs to a tracker with a seeding rule.
func (w *StallWatch) ruled(s Stalled, matches func(metainfo.Hash) bool) bool {
	var h metainfo.Hash
	if err := h.FromHexString(s.InfoHash); err != nil {
		return false
	}
	return matches(h) || (w.HostsMatch != nil && w.HostsMatch(s.Domains))
}

// tell notifies the owner unless the feed holds a recent alert of the same
// torrent. A failure is retried at the next check.
func (w *StallWatch) tell(ctx context.Context, now time.Time, s Stalled) {
	title := s.title()
	done, err := w.Notify.NotifiedSince(ctx, int(s.OwnerID), title, now.Add(-orDefault(w.Repeat, DefaultStallRepeat)))
	if err != nil {
		slog.Error("publicationseed: read the notification feed", "err", err)
		return
	}
	if done {
		return
	}
	hours := int(orDefault(w.After, DefaultStallAfter).Hours())
	body := fmt.Sprintf("You asked to seed it from Drive, but it has been stopped for over %d h: %s. The tracker may count this as hit and run.", hours, s.Reason)
	slog.Warn("publicationseed: seed stalled", "torrent", s.InfoHash, "owner", s.OwnerID, "reason", s.Reason)
	if err := w.Notify.NotifyUserAt(ctx, int(s.OwnerID), title, body, stallURL); err != nil {
		slog.Error("publicationseed: notify a stalled seed", "err", err)
	}
}

func orDefault(d, def time.Duration) time.Duration {
	if d > 0 {
		return d
	}
	return def
}
