package publicationstream

import (
	"context"
	"fmt"
	"time"

	"github.com/anacrolix/torrent"
)

// readStart is one read of a Body.Read cycle as startRead armed it under
// b.mu: the reader, its cancellable context and the offset it reads at.
type readStart struct {
	r         torrent.Reader
	rctx      context.Context
	cancel    context.CancelFunc
	stopFault func() bool
	offset    int64
}

// enterCycle starts one Read call's ownership of the source, or reports
// false when the body is closed. The cycle is entered and its watchdog
// registered under one lock: a Close that sees active > 0 knows the watchdog
// is registered too, so its wait for it (after the cycle) really waits.
// Registered outside the lock, Close could find nothing to wait for and
// return while the watchdog was about to start.
func (b *Body) enterCycle() bool {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.closed {
		return false
	}
	b.active++
	if b.watchdogDone == nil {
		b.watchdogDone = make(chan struct{})
		go b.watchdog(b.watchdogDone)
	}
	return true
}

// startRead decides, under b.mu, whether the next read may run and arms it.
// A non-nil error ends the Read call with (0, err).
func (b *Body) startRead() (readStart, error) {
	b.mu.Lock()
	if b.closed {
		b.mu.Unlock()
		return readStart{}, ErrClosed
	}
	offset := b.next
	// The attempt (or the Source) is done: end before touching the
	// reader. The reader may already be gone (the rebuild path closes it
	// before rebuilding), and a Read after that used to call SetContext
	// on a nil reader.
	if b.ctx.Err() != nil {
		b.mu.Unlock()
		return readStart{}, b.attemptEnded(offset)
	}
	// Checked synchronously before every read: bytes already in the
	// cache are served without consulting the read's context, so the
	// asynchronous wake below alone would let a faulted Source keep
	// delivering them.
	if ferr := b.src.storageFault(); ferr != nil {
		b.mu.Unlock()
		return readStart{}, b.fail(offset, ferr)
	}
	r := b.r
	if r == nil {
		// Terminal: the reader was closed for a recovery that then
		// failed. Nothing but a successful recovery reopens one, so the
		// body reports that failure again instead of reading on.
		err := b.srcErr
		b.mu.Unlock()
		if err == nil {
			err = fmt.Errorf("%w: the torrent reader is gone", ErrReadFailed)
		}
		return readStart{}, err
	}
	rctx, cancel := context.WithCancel(b.ctx)
	// A storage fault wakes a read blocked on data that is not coming. The
	// callback runs asynchronously (in its own goroutine), so it only
	// shortens the wait; the checks before and after the read decide.
	stopFault := context.AfterFunc(b.src.faultCtx, cancel)
	b.readCancel = cancel
	// The stall clock of THIS read starts now: time the consumer spent
	// not reading is not a stall of the peer.
	b.last.Store(time.Now().UnixNano())
	b.mu.Unlock()
	return readStart{r: r, rctx: rctx, cancel: cancel, stopFault: stopFault, offset: offset}, nil
}

// readOnce runs the read startRead armed and disarms it; closed reports
// that Close arrived meanwhile.
func (b *Body) readOnce(st readStart, p []byte) (n int, closed bool, err error) {
	st.r.SetContext(st.rctx)
	n, err = st.r.Read(p)
	st.stopFault()
	st.cancel()
	b.mu.Lock()
	b.readCancel = nil
	closed = b.closed
	b.mu.Unlock()
	return n, closed, err
}

// deliver accounts the bytes handed to the caller.
func (b *Body) deliver(p []byte) {
	b.mu.Lock()
	b.next += int64(len(p))
	b.hash.Write(p)
	b.retries = 0
	b.mu.Unlock()
	b.progress()
}

// recoverRead decides what follows a read that delivered nothing and did not
// end the file. nil means read again; an error ends the Read call with
// (0, err).
func (b *Body) recoverRead(offset int64, readErr error) error {
	// The attempt was cancelled or the Source closed: end now, whatever
	// the reader reported, and never as a stall.
	if b.ctx.Err() != nil {
		return b.attemptEnded(offset)
	}
	// A storage fault is terminal: no stall, retry or rebuild over a
	// storage that refuses writes.
	if ferr := b.src.storageFault(); ferr != nil {
		return b.fail(offset, ferr)
	}
	if b.last.Load() == 0 {
		// The watchdog cancelled this read: decide here, in the reading
		// goroutine, what the stall recovery is.
		b.callRecoveryHook("stall")
		action, reason := b.src.stallDecision()
		b.stall.Add(1)
		return b.recoverStall(offset, action, reason, readErr)
	}
	if readErr == nil {
		return nil
	}
	b.callRecoveryHook("storage")
	return b.retryRead(offset, readErr)
}

// recoverStall executes the stall recovery the source decided; nil means
// read again.
func (b *Body) recoverStall(offset int64, action stallAction, reason string, readErr error) error {
	switch action {
	case stallReadd:
		b.src.addPeers()
		b.rearm()
		b.src.logger.Warn("reader stalled; re-added peers", "offset", offset, "reason", reason)
		return nil
	case stallWait:
		b.src.addPeers()
		b.rearm()
		b.src.logger.Info("reader stalled; waiting for swarm peers", "offset", offset, "reason", reason)
		return nil
	case stallRebuild:
		return b.rebuildAndReopen(offset, reason)
	case stallFail:
		return b.fail(offset, fmt.Errorf("%w at offset %d: %s", ErrStalled, offset, reason))
	}
	return b.retryRead(offset, readErr)
}

// rebuildAndReopen replaces the torrent client and re-opens the reader at
// offset; nil means read again.
func (b *Body) rebuildAndReopen(offset int64, reason string) error {
	b.closeReader()
	// The rebuild runs under the ATTEMPT's context: cancelling the
	// attempt or closing the body ends it where it is (cache re-hash
	// included) instead of after the verification budget.
	installed, rerr := b.src.rebuild(b.ctx)
	if b.ctx.Err() != nil {
		// A rebuild that installed nothing gives its reserved budget
		// back; one that already swapped the client keeps it spent. The
		// read ends as a cancellation (or as ErrClosed when the body
		// was closed), never as a stall, either way.
		if !installed {
			b.src.unreserveRebuild()
		}
		return b.attemptEnded(offset)
	}
	if ferr := b.src.storageFault(); ferr != nil {
		if !installed {
			b.src.unreserveRebuild()
		}
		return b.fail(offset, ferr)
	}
	if rerr != nil {
		return b.fail(offset, fmt.Errorf("%w: %w", ErrStalled, rerr))
	}
	if oerr := b.openReaderAt(offset); oerr != nil {
		return b.fail(offset, fmt.Errorf("re-opening reader after client rebuild: %w", oerr))
	}
	b.rearm()
	b.src.logger.Warn("reader stalled; rebuilt client", "offset", offset, "reason", reason)
	return nil
}

// retryRead handles a read that is not a stall: a storage read error
// (evicted piece) or a torrent error. It re-opens the reader at the same
// offset a bounded number of times before giving up; nil means read again.
func (b *Body) retryRead(offset int64, readErr error) error {
	b.src.storageErrors.Add(1)
	b.mu.Lock()
	b.retries++
	retries := b.retries
	b.mu.Unlock()
	if retries > maxReadRetries {
		return b.fail(offset, fmt.Errorf("%w at offset %d after %d retries: %v", ErrReadFailed, offset, maxReadRetries, readErr))
	}
	if oerr := b.openReaderAt(offset); oerr != nil {
		return b.fail(offset, fmt.Errorf("%w: re-opening reader: %v", ErrReadFailed, oerr))
	}
	return nil
}
