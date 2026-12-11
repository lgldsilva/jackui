package publicationworker

import (
	"time"

	"github.com/lgldsilva/jackui/internal/publicationintent"
)

// Throttle is the provider asking to come back later for one ACCOUNT (a rate
// limit, or a quota such as the 750 GB a Drive account may upload a day):
// none of that account's intents can make progress until then, so the
// worker pauses that account's uploads — and only those: the node keeps
// uploading for the other accounts — instead of failing, or burning a
// backoff on, each intent it tries.
type Throttle struct {
	// Reason is logged and reported (OnThrottle); never a secret.
	Reason string
	// Long marks a quota (hours) rather than a rate limit (minutes).
	Long bool
	// RetryAfter is the provider's own wait, when it sent one.
	RetryAfter time.Duration
}

// Throttle defaults: a rate limit pauses from ThrottleBase, a quota from
// ThrottleQuotaBase, each consecutive throttle of the account doubling it
// up to ThrottleMax (a provider's Retry-After may ask for longer). A
// finished intent of the account ends its streak.
const (
	defaultThrottleBase      = time.Minute
	defaultThrottleQuotaBase = 15 * time.Minute
	defaultThrottleMax       = time.Hour
)

// pause is one account's throttle streak and when its pause ends.
type pause struct {
	streak int
	until  time.Time
}

// throttled pauses account after th: its n-th consecutive throttle waits
// base·2^(n-1), capped at ThrottleMax, and never less than RetryAfter.
func (w *worker) throttled(account string, th Throttle) {
	if w.pauses == nil {
		w.pauses = map[string]pause{}
	}
	p := w.pauses[account]
	p.streak++
	base := w.cfg.ThrottleBase
	if th.Long {
		base = w.cfg.ThrottleQuotaBase
	}
	d := base
	for i := 1; i < p.streak && d < w.cfg.ThrottleMax; i++ {
		d *= 2
	}
	d = max(min(d, w.cfg.ThrottleMax), th.RetryAfter)
	p.until = w.now().Add(d)
	w.pauses[account] = p
	w.cfg.Logger.Warn("publication worker: the provider is throttling an account; pausing its uploads",
		"node", w.cfg.Node.NodeID, "reason", th.Reason, "quota", th.Long, "consecutive", p.streak, "resume_at", p.until.Format(time.RFC3339))
	if w.cfg.OnThrottle != nil {
		w.cfg.OnThrottle(account, p.until, th.Reason)
	}
}

// progressed ends account's throttle streak once one of its intents finished.
func (w *worker) progressed(account string) {
	if _, ok := w.pauses[account]; !ok {
		return
	}
	delete(w.pauses, account)
	w.cfg.Logger.Info("publication worker: the provider accepts the account's uploads again", "node", w.cfg.Node.NodeID)
	if w.cfg.OnThrottle != nil {
		w.cfg.OnThrottle(account, time.Time{}, "")
	}
}

// paused reports whether account's uploads wait out a throttle now.
func (w *worker) paused(account string) bool {
	p, ok := w.pauses[account]
	return ok && w.now().Before(p.until)
}

// pausedAccounts lists the accounts paused now (the listing skips their
// intents). A streak whose pause ended long ago (ThrottleMax past it) is
// forgotten: the account was not tried since, so its next throttle starts
// over.
func (w *worker) pausedAccounts() []string {
	now := w.now()
	var out []string
	for account, p := range w.pauses {
		switch {
		case now.Before(p.until):
			if len(out) < publicationintent.MaxExcludedAccounts {
				out = append(out, account)
			}
		case now.Sub(p.until) > w.cfg.ThrottleMax:
			delete(w.pauses, account)
		}
	}
	return out
}

func (w *worker) now() time.Time {
	if w.clock != nil {
		return w.clock()
	}
	return time.Now()
}
