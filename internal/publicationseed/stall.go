package publicationseed

import (
	"context"
	"fmt"
	"log/slog"
	"slices"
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
	titlePrefix        = "Not seeding: "
	summaryTitle       = titlePrefix + "several torrents"
	// maxStallNames bounds the torrents a summary names.
	maxStallNames = 5
	// maxStallTags bounds the other ones it lists by tag: a push holds 4 KB.
	maxStallTags = 100
)

// Stalled is one torrent its owner asked to seed from Drive that seeds
// nothing: its files are on Drive, none is archived or still uploading, the
// owner does not seed it another way, and the reconciler recorded why.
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

// tag identifies the torrent in the feed, whatever the alert says around it.
func (s Stalled) tag() string { return "[" + s.InfoHash[:min(8, len(s.InfoHash))] + "]" }

// label is the torrent's name carrying its tag.
func (s Stalled) label() string {
	if strings.Contains(s.Name, s.tag()) {
		return s.Name
	}
	return s.Name + " " + s.tag()
}

// StallNotifier is the user's notification feed (push.Sender).
type StallNotifier interface {
	// NotifiedSince: what the user was told since, by title prefix.
	NotifiedSince(ctx context.Context, userID int, prefix string, since time.Time) ([]string, error)
	NotifyUserAt(ctx context.Context, userID int, title, body, url string) error
}

// StallWatch warns the owner of a torrent of a tracker with a seeding rule
// (seed_trackers) when its seed from Drive has been stopped for hours: the
// tracker's clock keeps running. How long is counted in memory, from the first
// check that saw the stall, so a restart starts over; the feed itself keeps a
// restart from repeating an alert.
type StallWatch struct {
	Commit func(context.Context, []Stalled, int) ([]Stalled, error)
	Push   func(context.Context, int, string, string, string, string) error
	List   func(ctx context.Context) ([]Stalled, error)
	Notify StallNotifier
	// HostsMatch tells whether any host belongs to a seed tracker.
	HostsMatch func(hosts []string) bool
	// After and Repeat default to DefaultStallAfter and DefaultStallRepeat.
	After, Repeat time.Duration

	// Only the ticking goroutine touches these.
	since map[string]time.Time
	next  time.Time
	// told: when each torrent was last told, for a feed trimmed since.
	told map[string]time.Time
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
	due := map[int64][]Stalled{}
	for _, s := range list {
		if !w.ruled(s, matches) {
			continue
		}
		first, ok := w.since[s.key()]
		if !ok {
			first = now
		}
		seen[s.key()] = first
		if now.Sub(first) >= orDefault(w.After, DefaultStallAfter) && !w.toldLately(now, s) {
			due[s.OwnerID] = append(due[s.OwnerID], s)
		}
	}
	w.since = seen
	for owner, stalled := range due {
		w.tell(ctx, now, int(owner), stalled)
	}
}

// toldLately: this process told the owner about s within Repeat.
func (w *StallWatch) toldLately(now time.Time, s Stalled) bool {
	at, ok := w.told[s.key()]
	return ok && now.Sub(at) < orDefault(w.Repeat, DefaultStallRepeat)
}

// ruled: the torrent belongs to a tracker with a seeding rule.
func (w *StallWatch) ruled(s Stalled, matches func(metainfo.Hash) bool) bool {
	var h metainfo.Hash
	if err := h.FromHexString(s.InfoHash); err != nil {
		return false
	}
	return matches(h) || (w.HostsMatch != nil && w.HostsMatch(s.Domains))
}

// tell sends an owner ONE alert per check, however many torrents are due: a
// Drive mount that goes away stops them all at once, and the feed is short.
// The feed remembers, by torrent, what a restart forgot. A failure is retried
// at the next check.
func (w *StallWatch) tell(ctx context.Context, now time.Time, owner int, due []Stalled) {
	sent, err := w.Notify.NotifiedSince(ctx, owner, titlePrefix, now.Add(-orDefault(w.Repeat, DefaultStallRepeat)))
	if err != nil {
		slog.Error("publicationseed: read the notification feed", "err", err)
		return
	}
	feed := strings.Join(sent, "\n")
	due = slices.DeleteFunc(due, func(s Stalled) bool { return strings.Contains(feed, s.tag()) })
	if len(due) == 0 {
		return
	}
	hours := int(orDefault(w.After, DefaultStallAfter).Hours())
	if w.Commit != nil {
		sent, err := w.Commit(ctx, due, hours)
		if err != nil {
			slog.ErrorContext(ctx, "publicationseed: commit stalled seed alert", "owner", owner, "err", err)
			return
		}
		kept := map[string]bool{}
		for _, x := range sent {
			kept[x.key()] = true
		}
		for _, s := range due {
			if !kept[s.key()] {
				delete(w.since, s.key())
				delete(w.told, s.key())
			}
		}
		if len(sent) > 0 {
			w.markTold(now, sent)
			title, body := alertFor(sent, hours)
			w.pushCommitted(ctx, owner, title, body)
		}
		return
	}
	title, body := alertFor(due, hours)
	slog.Warn("publicationseed: seeds stalled", "owner", owner, "torrents", len(due), "first", due[0].InfoHash, "reason", due[0].Reason)
	if err := w.Notify.NotifyUserAt(ctx, owner, title, body, stallURL); err != nil {
		slog.Error("publicationseed: notify a stalled seed", "err", err)
		return
	}
	w.markTold(now, due)
}

// SendCommitted returns an error only if listing subscriptions failed before
// any delivery. Retry that lookup once within the same check's deadline.
func (w *StallWatch) pushCommitted(ctx context.Context, owner int, title, body string) {
	if w.Push == nil {
		return
	}
	for attempt := 1; attempt <= 2; attempt++ {
		err := w.Push(ctx, owner, title, body, "", stallURL)
		if err == nil {
			return
		}
		slog.ErrorContext(ctx, "publicationseed: push committed stalled seed alert", "owner", owner, "attempt", attempt, "err", err)
		if ctx.Err() != nil {
			return
		}
	}
}

func (w *StallWatch) markTold(now time.Time, due []Stalled) {
	if w.told == nil {
		w.told = map[string]time.Time{}
	}
	for k, at := range w.told {
		if now.Sub(at) >= orDefault(w.Repeat, DefaultStallRepeat) {
			delete(w.told, k)
		}
	}
	for _, s := range due {
		w.told[s.key()] = now
	}
}

// alertFor words the alert of one owner's stalled torrents.
func alertFor(due []Stalled, hours int) (title, body string) {
	if len(due) == 1 {
		return titlePrefix + due[0].label(), fmt.Sprintf("You asked to seed it from Drive, but it has been stopped for over %d h: %s. The tracker may count this as hit and run.", hours, due[0].Reason)
	}
	lines := []string{fmt.Sprintf("%d torrents you asked to seed from Drive have been stopped for over %d h. The tracker may count this as hit and run.", len(due), hours)}
	for _, s := range due[:min(maxStallNames, len(due))] {
		lines = append(lines, "• "+s.label()+": "+s.Reason)
	}
	if more := len(due) - maxStallNames; more > 0 {
		line := fmt.Sprintf("… and %d more:", more)
		for _, s := range due[maxStallNames:min(len(due), maxStallNames+maxStallTags)] {
			line += " " + s.tag()
		}
		lines = append(lines, line)
	}
	return summaryTitle, strings.Join(lines, "\n")
}

func orDefault(d, def time.Duration) time.Duration {
	if d > 0 {
		return d
	}
	return def
}
