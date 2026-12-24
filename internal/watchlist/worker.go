package watchlist

import (
	"bytes"
	"context"
	"fmt"
	"io"
	"log"
	"net/http"
	"strings"
	"sync"
	"time"

	"github.com/lgldsilva/jackui/internal/httpretry"
	"github.com/lgldsilva/jackui/internal/jackett"
)

// Searcher is the subset of jackett.Client the worker depends on. Stays small
// so unit tests can fake it without spinning up an HTTP server.
type Searcher interface {
	Search(query, category string, indexers []string) ([]jackett.Result, error)
}

// Notifier publishes the new hit to the user's chosen channel. Implementations:
// the live ntfy.sh poster (NtfyPoster) and a test-friendly recorder.
type Notifier interface {
	Notify(ctx context.Context, topic, title, body, magnet string) error
}

// Enqueuer pushes a hit straight into the downloads queue — implemented by
// downloads.(*Store).EnqueueMagnet. It reports whether it added the torrent:
// false when the owner already had it. Kept as an interface so tests can record
// calls without a real store.
type Enqueuer interface {
	EnqueueMagnet(ctx context.Context, userID int, infoHash, name, magnet, tracker string) (added bool, err error)
}

// UserNotifier delivers a hit to the user's own channels (in-app feed + Web
// Push) — implemented by push.(*Sender). Runs alongside ntfy, which remains
// topic-based.
type UserNotifier interface {
	NotifyUser(ctx context.Context, userID int, title, body, magnet string) error
}

// maxAutoPerPass caps auto-downloads per watchlist per worker pass so a sudden
// burst of matching releases can't flood the queue in one sweep — the rest are
// still notified and wait in the backlog (up to maxBacklog) for the next passes.
const maxAutoPerPass = 3

// Worker is a per-item scheduler: every tick (1 min) it checks only the
// watchlists whose next_check_at is due, then re-arms them from their own
// schedule. Kick(id) short-circuits the wait for a single item (used right after
// create so the user gets instant feedback). Stateless; safe to stop+restart.
type Worker struct {
	store        *Store
	searcher     Searcher
	notifier     Notifier
	enqueuer     Enqueuer     // optional: enables auto-download (nil = notify-only)
	userNotifier UserNotifier // optional: in-app feed + Web Push per user
	defaultTopic string
	interval     time.Duration // server default for "interval" items with Minutes <= 0
	tick         time.Duration // scheduler resolution (1 min; tests shrink it)
	startDelay   time.Duration // boot grace before the first pass (tests shrink it)
	// searchTimeout is shorter than the pass budget, so a Jackett that hangs
	// leaves time to queue the backlog (tests shrink it).
	searchTimeout time.Duration
	kick          chan int // watchlist IDs to check immediately
	stop          chan struct{}
	ctx           context.Context // cancelled by Stop: aborts an in-flight pass
	cancel        context.CancelFunc
	stopOnce      sync.Once      // guards close(stop) against a double Stop() panic
	wg            sync.WaitGroup // Stop() waits for the goroutine to actually exit
}

// SetEnqueuer enables auto-download by wiring the downloads queue. Call before
// Start — the worker goroutine reads the field without a lock.
func (w *Worker) SetEnqueuer(e Enqueuer) { w.enqueuer = e }

func NewWorker(store *Store, searcher Searcher, notifier Notifier, defaultTopic string, interval time.Duration) *Worker {
	if interval <= 0 {
		interval = DefaultInterval
	}
	if store != nil && store.DefaultEvery <= 0 {
		store.DefaultEvery = interval
	}
	ctx, cancel := context.WithCancel(context.Background())
	return &Worker{
		ctx:           ctx,
		cancel:        cancel,
		store:         store,
		searcher:      searcher,
		notifier:      notifier,
		defaultTopic:  defaultTopic,
		interval:      interval,
		tick:          time.Minute,
		startDelay:    30 * time.Second,
		searchTimeout: 4 * time.Minute,
		kick:          make(chan int, 16),
		stop:          make(chan struct{}),
	}
}

// SetUserNotifier wires the per-user channel (in-app feed + Web Push). Call
// before Start — the worker goroutine reads the field without a lock.
func (w *Worker) SetUserNotifier(n UserNotifier) { w.userNotifier = n }

func (w *Worker) Start() {
	w.wg.Add(1)
	go func() {
		defer w.wg.Done()
		// Don't fire instantly on startup — give jackett a beat to come up after
		// a container restart and avoid racing with library/auth migrations. But
		// make the wait INTERRUPTIBLE: a fast shutdown shouldn't block ~30s, nor
		// run a full poll against stores that are already closing.
		select {
		case <-w.stop:
			return
		case <-time.After(w.startDelay):
		}
		w.runDue()
		t := time.NewTicker(w.tick)
		defer t.Stop()
		for {
			select {
			case <-w.stop:
				return
			case <-t.C:
				w.runDue()
			case id := <-w.kick:
				w.checkOne(id)
			}
		}
	}()
}

// Kick schedules an immediate background check of one watchlist (e.g. right
// after create). Non-blocking: if the buffer is full the regular scheduled
// pass covers it. Safe on a nil Worker so handlers can stay nil-tolerant.
func (w *Worker) Kick(id int) {
	if w == nil {
		return
	}
	select {
	case w.kick <- id:
	default:
	}
}

// Stop signals the worker and waits for its goroutine to exit. sync.Once makes
// a second call safe (double close(stop) would otherwise panic); WaitGroup
// ensures no runOnce is still touching the stores after Stop returns.
// Cancelling the context aborts a pass that is mid-search: process shutdown
// only grants every cleanup a few seconds in total before it force-exits.
func (w *Worker) Stop() {
	w.stopOnce.Do(func() {
		w.cancel()
		close(w.stop)
	})
	w.wg.Wait()
}

// RunOnce checks every watchlist regardless of schedule — tests / manual triggers.
func (w *Worker) RunOnce() {
	lists, err := w.store.ListAll(w.ctx)
	if err != nil {
		log.Printf("watchlist: ListAll failed: %v", err)
		return
	}
	w.processLists(lists)
}

// runDue is the scheduled pass: only items whose next_check_at is due.
func (w *Worker) runDue() {
	lists, err := w.store.ListDue(w.ctx, time.Now())
	if err != nil {
		log.Printf("watchlist: ListDue failed: %v", err)
		return
	}
	w.processLists(lists)
}

// checkOne handles a Kick: immediate check of a single watchlist.
func (w *Worker) checkOne(id int) {
	wl, err := w.store.getByID(w.ctx, id)
	if err != nil {
		log.Printf("watchlist[%d]: kick lookup failed: %v", id, err)
		return
	}
	w.processLists([]Watchlist{*wl})
}

func (w *Worker) processLists(lists []Watchlist) {
	if len(lists) == 0 {
		return
	}
	ctx, cancel := context.WithTimeout(w.ctx, 5*time.Minute)
	defer cancel()
	for _, wl := range lists {
		// Checked before arm re-arms the item, so a list skipped by a
		// shutdown (or the pass budget) stays due for the next pass.
		if ctx.Err() != nil {
			return
		}
		// Read again: the searches before this one can take minutes, and a watch
		// edited meanwhile must get its baseline, not a pass on its old query.
		current, err := w.store.getByID(ctx, wl.ID)
		if err != nil {
			log.Printf("watchlist[%d]: skipped: %v", wl.ID, err)
			continue
		}
		w.processOne(ctx, current)
	}
}

// newHit is a previously-unseen result gathered during one worker pass. Hits
// are buffered so the pass notifies ONCE (see notifyHits) instead of per result.
type newHit struct {
	hash    string
	title   string
	seeders int
	size    int64
	magnet  string
	auto    bool // enqueued into the downloads queue this pass
}

func (w *Worker) processOne(ctx context.Context, wl *Watchlist) {
	if !w.arm(ctx, wl) {
		return // edited or deleted since it was read
	}
	sctx, cancel := context.WithTimeout(ctx, w.searchTimeout)
	results, err := search(sctx, w.searcher, wl.Query, wl.Category)
	cancel()
	if err != nil {
		log.Printf("watchlist[%d]: jackett search failed: %v", wl.ID, err)
	}
	// A search takes minutes: from here on the watch as it is now decides.
	baseline := wl.LastChecked.IsZero()
	if wl = w.reread(ctx, wl); wl == nil {
		return
	}
	// The first pass after create (or after an edit that widens the search)
	// ONLY seeds the "seen" baseline — it neither auto-downloads nor notifies.
	// Otherwise saving a watchlist would immediately dump its entire current
	// result set (hundreds of releases) on the user, ignoring the schedule they
	// picked; from here on only genuinely NEW releases are surfaced, on schedule.
	if baseline {
		if err == nil {
			w.seedBaseline(ctx, wl, results)
		}
		return
	}
	// What waited goes first, which also makes room for the new hits.
	pass := newAutoPass()
	w.drainBacklog(ctx, wl, pass)
	hits := w.recordResults(ctx, wl, results)
	if len(hits) == 0 {
		return
	}
	w.drainBacklog(ctx, wl, pass)
	for i := range hits {
		hits[i].auto = pass.queued[hits[i].hash]
	}
	w.notifyHits(ctx, wl, hits)
}

// reread returns the watch as it is now, or nil when the pass must stop: it is
// gone, searches for something else, or needs a new baseline.
func (w *Worker) reread(ctx context.Context, wl *Watchlist) *Watchlist {
	now, err := w.store.getByID(ctx, wl.ID)
	if err != nil {
		log.Printf("watchlist[%d]: gone during its search: %v", wl.ID, err)
		return nil
	}
	if now.Query != wl.Query || now.Category != wl.Category || now.LastChecked.IsZero() != wl.LastChecked.IsZero() {
		return nil
	}
	return now
}

func (w *Worker) resolveTopic(wl *Watchlist) string {
	if wl.NtfyTopic != "" {
		return wl.NtfyTopic
	}
	return w.defaultTopic
}

// recordResults marks the results as seen and returns the previously unseen
// ones. Those the watch wants to download go to the backlog, where drainBacklog
// takes them from. Notification is deferred to notifyHits so an entire pass
// emits a single aggregated message instead of one alert per result.
func (w *Worker) recordResults(ctx context.Context, wl *Watchlist, results []jackett.Result) []newHit {
	var hits []newHit
	for _, r := range results {
		if r.Seeders < wl.MinSeeders || r.InfoHash == "" {
			continue
		}
		var isNew bool
		var err error
		if w.wantsAuto(wl, r) {
			isNew, err = w.store.markSeenForLater(ctx, wl, r)
		} else {
			isNew, err = markSeen(ctx, w.store.db, wl.ID, r)
		}
		if err != nil {
			log.Printf("watchlist[%d]: MarkSeen failed: %v", wl.ID, err)
			continue
		}
		if isNew {
			hits = append(hits, newHit{hash: r.InfoHash, title: r.Title, seeders: r.Seeders, size: r.Size, magnet: pickMagnet(r)})
		}
	}
	return hits
}

// notifyHits emits ONE notification per pass covering every new hit. A single
// release keeps its own title + magnet; several collapse into a summary that
// names the watchlist and lists the first few releases — the user gets one
// alert per watch, not one per result.
func (w *Worker) notifyHits(ctx context.Context, wl *Watchlist, hits []newHit) {
	title, body, magnet := aggregateHits(wl, hits)
	// Per-user channel (in-app feed + Web Push) — independent of ntfy topics.
	if w.userNotifier != nil {
		if err := w.userNotifier.NotifyUser(ctx, wl.UserID, title, body, magnet); err != nil {
			log.Printf("watchlist[%d]: user notify failed: %v", wl.ID, err)
		}
	}
	topic := w.resolveTopic(wl)
	if topic == "" || w.notifier == nil {
		return
	}
	if err := w.notifier.Notify(ctx, topic, title, body, magnet); err != nil {
		log.Printf("watchlist[%d]: notify failed: %v", wl.ID, err)
	}
}

// maxHitList caps how many release titles an aggregated summary spells out
// before collapsing the remainder into a "+N" line, so a burst of hits can't
// produce a wall-of-text push.
const maxHitList = 6

// aggregateHits renders a pass's notification. One hit reads exactly as before
// (release title + "S seeders · size", flagged when queued) so single-result
// alerts and their magnet action are unchanged. Multiple hits collapse into a
// summary titled by the watchlist query; it carries no single magnet (the push
// deep-links to /watchlist instead).
func aggregateHits(wl *Watchlist, hits []newHit) (title, body, magnet string) {
	if len(hits) == 1 {
		h := hits[0]
		body = fmt.Sprintf("%d seeders · %s", h.seeders, humanSize(h.size))
		if h.auto {
			body = "⬇ in download queue · " + body
		}
		return h.title, body, h.magnet
	}
	autoCount := 0
	for _, h := range hits {
		if h.auto {
			autoCount++
		}
	}
	lines := make([]string, 0, maxHitList+1)
	for i, h := range hits {
		if i >= maxHitList {
			lines = append(lines, fmt.Sprintf("… and %d more", len(hits)-maxHitList))
			break
		}
		lines = append(lines, "• "+h.title)
	}
	body = strings.Join(lines, "\n")
	if autoCount > 0 {
		body = fmt.Sprintf("⬇ %d in download queue\n", autoCount) + body
	}
	return fmt.Sprintf("%s: %d new results", wl.Query, len(hits)), body, ""
}

// wantsAuto reports whether the watchlist opted in to downloading r and the
// release passes its quality filters.
func (w *Worker) wantsAuto(wl *Watchlist, r jackett.Result) bool {
	return wl.AutoDownload && w.enqueuer != nil && pickMagnet(r) != "" && wl.MatchesFilters(r.Title, r.Size)
}

func pickMagnet(r jackett.Result) string {
	if r.MagnetURI != "" {
		return r.MagnetURI
	}
	return r.Link
}

func humanSize(n int64) string {
	const k = 1024
	if n < k {
		return fmt.Sprintf("%d B", n)
	}
	units := []string{"KB", "MB", "GB", "TB"}
	v := float64(n) / k
	u := 0
	for v >= k && u < len(units)-1 {
		v /= k
		u++
	}
	return fmt.Sprintf("%.2f %s", v, units[u])
}

// NtfyPoster posts to https://ntfy.sh/<topic> with a magnet click-action.
// Uses the public ntfy.sh by default; can point to a self-hosted instance.
type NtfyPoster struct {
	BaseURL string // default "https://ntfy.sh"
	Token   string // optional access token for protected topics (Authorization: Bearer)
	Client  *http.Client
}

func (n *NtfyPoster) Notify(ctx context.Context, topic, title, body, magnet string) error {
	if topic == "" {
		return nil
	}
	base := n.BaseURL
	if base == "" {
		base = "https://ntfy.sh"
	}
	client := n.Client
	if client == nil {
		client = &http.Client{Timeout: 10 * time.Second}
	}
	url := fmt.Sprintf("%s/%s", strings.TrimRight(base, "/"), topic)
	req, err := http.NewRequestWithContext(ctx, "POST", url, bytes.NewBufferString(body))
	if err != nil {
		return httpretry.RedactURL(err) // the path holds the topic
	}
	req.Header.Set("Title", title)
	req.Header.Set("Tags", "jackui,torrent")
	if n.Token != "" {
		req.Header.Set("Authorization", "Bearer "+n.Token)
	}
	if magnet != "" {
		req.Header.Set("Actions", fmt.Sprintf("view, Open magnet, %s", magnet))
	}
	resp, err := client.Do(req)
	if err != nil {
		return httpretry.RedactURL(err) // the path holds the topic
	}
	// Drain (capped) before Close so the keep-alive connection can be reused.
	defer func() {
		_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 8<<10))
		_ = resp.Body.Close()
	}()
	if resp.StatusCode >= 300 {
		return fmt.Errorf("ntfy returned %d", resp.StatusCode)
	}
	return nil
}
