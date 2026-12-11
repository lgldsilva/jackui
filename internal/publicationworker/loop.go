package publicationworker

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/lgldsilva/jackui/internal/nodelease"
	"github.com/lgldsilva/jackui/internal/publicationintent"
)

type retry struct {
	failures int
	next     time.Time
}

type worker struct {
	cfg   Config
	ctx   context.Context
	stop  context.CancelCauseFunc
	retry map[string]retry
	// pauses are the accounts a provider throttle paused (by account id).
	pauses map[string]pause
	clock  func() time.Time
}

// loop runs passes until the context ends; it waits Poll after any pass that
// finished no intent, so nothing spins on intents that do not move.
func (w *worker) loop() {
	// A worker starts with no pause (they live in memory): forget any a
	// previous run of this node recorded.
	if w.cfg.OnThrottle != nil {
		w.cfg.OnThrottle("", time.Time{}, "")
	}
	for w.ctx.Err() == nil {
		if w.pass() {
			continue
		}
		timer := time.NewTimer(w.cfg.Poll)
		select {
		case <-w.ctx.Done():
			timer.Stop()
		case <-timer.C:
		}
	}
}

// pass lists the node's claimable intents (minus those in backoff) and
// executes them in order. It reports whether any intent finished.
func (w *worker) pass() bool {
	cands, err := w.cfg.Intents.ClaimableForNodeExcept(w.ctx, w.cfg.Node.NodeID, w.cfg.Batch, w.backingOff(), w.pausedAccounts())
	if err != nil {
		if w.ctx.Err() == nil {
			w.cfg.Logger.Warn("publication worker: listing claimable intents failed", "node", w.cfg.Node.NodeID, "err", err)
		}
		return false
	}
	finished := false
	now := time.Now()
	for _, c := range cands {
		if w.ctx.Err() != nil {
			break
		}
		// The exclude list is capped (MaxExcluded): an intent past the cap
		// may still be listed inside its backoff.
		if r, ok := w.retry[c.IntentID]; ok && now.Before(r.next) {
			continue
		}
		// An account throttled during this pass: its next intents would
		// only be refused too; the other accounts' go on.
		if w.paused(c.AccountID) {
			continue
		}
		if w.execute(c) {
			finished = true
		}
	}
	return finished
}

// backingOff lists the intents still inside their backoff. An entry whose
// backoff ended is kept (its failure count makes the next backoff longer)
// until RetryMax past its end, then forgotten: usually the intent left the
// queue; if it was only not reached (listing failures, a full batch), its
// next failure starts again from RetryBase.
func (w *worker) backingOff() []string {
	now := time.Now()
	var out []string
	for id, r := range w.retry {
		switch {
		case now.Before(r.next):
			if len(out) < publicationintent.MaxExcluded {
				out = append(out, id)
			}
		case now.Sub(r.next) > w.cfg.RetryMax:
			delete(w.retry, id)
		}
	}
	return out
}

// execute runs one intent and classifies the outcome. It reports whether
// the intent reached a terminal state.
func (w *worker) execute(c publicationintent.Candidate) bool {
	in, err := w.cfg.Executor.Execute(w.ctx, c.OwnerID, c.IntentID, w.cfg.WorkerID)
	switch {
	case w.ctx.Err() != nil:
		return false
	case errors.Is(err, nodelease.ErrLeaseLost):
		// Fenced on the node (publicationintent.ErrNodeLeaseLost): this
		// instance no longer holds it, whatever the renewal loop last saw.
		w.cfg.Logger.Error("publication worker: execute fenced on the node; stopping", "node", w.cfg.Node.NodeID, "intent", c.IntentID)
		w.stop(ErrNodeLost)
		return false
	case errors.Is(err, publicationintent.ErrNodeMismatch):
		// Every intent listed here has this node as its source: the
		// Executor serves another node, and would refuse them all. Run
		// refuses that at start; this stays as a guard for an Executor
		// whose node changes afterwards.
		w.cfg.Logger.Error("publication worker: the executor serves another node; stopping", "node", w.cfg.Node.NodeID)
		w.stop(fmt.Errorf("%w: the executor's node lease is not %s", ErrInvalid, w.cfg.Node.NodeID))
		return false
	case in.State == publicationintent.RemoteVerified || in.State == publicationintent.Failed:
		// Terminal, whatever err says: Execute reports a terminal failure
		// as (Failed, cause).
		delete(w.retry, c.IntentID)
		w.progressed(c.AccountID)
		return true
	case errors.Is(err, publicationintent.ErrLeaseUnavailable), errors.Is(err, publicationintent.ErrLeaseLost):
		return false // another worker holds or took the intent
	case errors.Is(err, publicationintent.ErrAuthorizationRefused):
		// A definitive refusal (no grant, inactive owner, disabled
		// destination), not an authorizer that could not answer: a grant
		// rarely comes back within RetryBase, so wait RetryMax at once. Not
		// terminal — a restored grant resumes the intent.
		r := w.retry[c.IntentID]
		r.failures++
		r.next = time.Now().Add(w.cfg.RetryMax)
		w.retry[c.IntentID] = r
		w.cfg.Logger.Warn("publication worker: authorization refused for the intent's owner; backing off", "intent", c.IntentID,
			"owner", c.OwnerID, "failures", r.failures, "retry_in", w.cfg.RetryMax.String())
		return false
	}
	if th, ok := w.throttleOf(err); ok {
		// Not this intent's failure: it keeps its place and no backoff.
		w.throttled(c.AccountID, th)
		return false
	}
	r := w.retry[c.IntentID]
	r.failures++
	r.next = time.Now().Add(backoff(w.cfg, r.failures))
	w.retry[c.IntentID] = r
	w.cfg.Logger.Warn("publication worker: intent not finished; backing off", "intent", c.IntentID,
		"state", string(in.State), "failures", r.failures, "retry_in", time.Until(r.next).Round(time.Millisecond).String(), "err", err)
	return false
}

func (w *worker) throttleOf(err error) (Throttle, bool) {
	if err == nil || w.cfg.Throttled == nil {
		return Throttle{}, false
	}
	return w.cfg.Throttled(err)
}
