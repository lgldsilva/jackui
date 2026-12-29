package downloads

import (
	"context"
	"errors"
	"log"
	"time"

	"github.com/lgldsilva/jackui/internal/streamer"
)

// A torrent whose init failed goes back to the queue and waits before the next
// try, so it neither holds a slot nor hammers the network. Only failures that
// time cannot fix use up tries; an unreachable swarm or indexer is tried again
// for as long as the row stays in the queue. The wait lives in memory: a
// restart tries at once.

// maxInitRetries caps the tries of a failure that is not transient.
const maxInitRetries = 3

// initWaits is the wait after each failure in a row; the last one repeats.
var initWaits = [...]time.Duration{5 * time.Second, 30 * time.Second, 2 * time.Minute, 10 * time.Minute}

func initWaitAfter(failures int) time.Duration {
	return initWaits[min(max(failures, 1), len(initWaits))-1]
}

// initFailure is why an init did not get its torrent going.
type initFailure struct {
	msg       string // for the owner
	transient bool
}

func unreachable(msg string) initFailure { return initFailure{msg: msg, transient: true} }

func loadFailure(err error) initFailure {
	return initFailure{
		msg: loadTorrentFailure(err),
		transient: errors.Is(err, streamer.ErrMetadataTimeout) || errors.Is(err, streamer.ErrTorrentFetch) ||
			errors.Is(err, context.DeadlineExceeded),
	}
}

// initWait is the retry state of one row.
type initWait struct {
	failures  int       // in a row, for the length of the wait
	permanent int       // those among them that time cannot fix
	until     time.Time // zero: it may start
	// queuedSince and priority are the row's as it was sent back to the queue. A
	// user's resume or priority change, made on any node, shows as a difference.
	// queuedSince is zero until that write is committed.
	queuedSince time.Time
	priority    string
}

func (iw *initWait) touchedBy(d Download) bool {
	return !iw.queuedSince.IsZero() &&
		(d.Priority != iw.priority || d.QueuedSince == nil || !d.QueuedSince.Equal(iw.queuedSince))
}

// initRetries is guarded by Worker.mu. The zero value is ready.
type initRetries struct {
	now  func() time.Time // test seam; nil = time.Now
	rows map[int]*initWait
}

func (r *initRetries) forget(id int) { delete(r.rows, id) }

func (r *initRetries) clock() time.Time {
	if r.now != nil {
		return r.now()
	}
	return time.Now()
}

func (r *initRetries) waiting(id int) bool {
	iw := r.rows[id]
	return iw != nil && iw.until.After(r.clock())
}

// fail counts one more failure of d and sets its wait. It answers false, and
// forgets d, when d has no tries left.
func (r *initRetries) fail(d Download, transient bool) bool {
	iw := r.rows[d.ID]
	if iw == nil {
		iw = &initWait{}
	}
	iw.failures++
	if !transient {
		iw.permanent++
	}
	if iw.permanent >= maxInitRetries {
		r.forget(d.ID)
		return false
	}
	iw.until = r.clock().Add(initWaitAfter(iw.failures))
	iw.queuedSince, iw.priority = time.Time{}, d.Priority
	if r.rows == nil {
		r.rows = map[int]*initWait{}
	}
	r.rows[d.ID] = iw
	return true
}

// failOrRetry handles the failed init of one row.
func (w *Worker) failOrRetry(ctx context.Context, d Download, f initFailure) {
	recordInitOutcome(ctx, w.failInit(ctx, []Download{d}, f))
}

// failOrRetryGroup is failOrRetry for the rows sharing one init: one torrent,
// so one metric, one write and one notification.
func (w *Worker) failOrRetryGroup(ctx context.Context, g Group, f initFailure) {
	recordInitOutcome(ctx, w.failInit(ctx, g.Members, f))
}

// failInit sends the rows this init still owns back to the queue to wait, or
// marks them failed when they have no tries left. A cancelled init (the row was
// paused, removed or preempted, or the worker stops) changes nothing.
func (w *Worker) failInit(ctx context.Context, rows []Download, f initFailure) initOutcome {
	if errors.Is(ctx.Err(), context.Canceled) {
		return initOutcomeNone
	}
	waiting, failed := w.countInitFailure(ctx, rows, f.transient)
	outcome := initOutcomeNone
	if w.requeueToWait(waiting) {
		outcome = initOutcomeRetry
		w.reportInitWait(waiting[0], f)
	}
	for _, d := range failed {
		changed, err := w.store.failDownloading(w.writeCtx(), d, f.msg)
		if err != nil {
			log.Printf("downloads: failed to set error for download %d: %v", d.ID, err)
			continue
		}
		if !changed {
			continue
		}
		log.Printf("downloads: init #%d (%s) failed %d times, giving up: %s", d.ID, d.InfoHash, maxInitRetries, f.msg)
		if outcome != initOutcomeFailed {
			go w.sendNtfy(context.WithoutCancel(ctx), "Download failed: "+rowLabel(d), f.msg, "x,torrent")
			outcome = initOutcomeFailed
		}
	}
	return outcome
}

// countInitFailure records the failure of the rows the init still owns. Their
// pending entry goes in the same step: the next tick must find either the init
// or the wait.
func (w *Worker) countInitFailure(ctx context.Context, rows []Download, transient bool) (waiting, failed []Download) {
	w.mu.Lock()
	defer w.mu.Unlock()
	for _, d := range rows {
		if !w.ownsPendingLocked(d.ID, initGen(ctx)) {
			continue
		}
		w.clearPendingLocked(d.ID)
		if w.retries.fail(d, transient) {
			waiting = append(waiting, d)
		} else {
			failed = append(failed, d)
		}
	}
	return waiting, failed
}

// reportInitWait logs the wait and, when it first reaches the longest one,
// tells the owner: such a torrent never turns into a failed download.
func (w *Worker) reportInitWait(d Download, f initFailure) {
	w.mu.Lock()
	failures := 0
	if iw := w.retries.rows[d.ID]; iw != nil {
		failures = iw.failures
	}
	w.mu.Unlock()
	wait := initWaitAfter(failures)
	log.Printf("downloads: init #%d (%s) failure %d, next try in %v: %s", d.ID, d.InfoHash, failures, wait, f.msg)
	if failures == len(initWaits) {
		go w.sendNtfy(context.Background(), "Download not starting: "+rowLabel(d),
			f.msg+". Trying again every "+wait.String(), "hourglass,torrent")
	}
}

func rowLabel(d Download) string {
	if d.Name != "" {
		return d.Name
	}
	return d.InfoHash
}
