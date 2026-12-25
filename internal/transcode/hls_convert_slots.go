package transcode

import (
	"context"
	"log"

	"github.com/lgldsilva/jackui/internal/metrics/events"
)

// convertLimits bounds the conversion of local files on a node whose processor
// cannot keep up with many. The zero value limits nothing.
type convertLimits struct {
	height int // output lines; smaller sources keep their size
	slots  int // conversions at once, in the units of HLSStartOpts.ConvertCost
}

// SetConvertLimits caps the height and the number of simultaneous conversions of
// sessions that declare a ConvertCost. Call it before the first session.
func (m *HLSSessionManager) SetConvertLimits(height, slots int) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.convert = convertLimits{height: height, slots: slots}
}

// convertHeight is the output cap of a new session, 0 = the default one.
func (m *HLSSessionManager) convertHeight(opts HLSStartOpts) int {
	m.mu.Lock()
	defer m.mu.Unlock()
	if opts.Variant.Height > 0 || opts.ConvertCost <= 0 {
		return opts.Variant.Height
	}
	return m.convert.height
}

// conversion is one session's hold on the slots, from before its encoder starts
// until stop() is through with it.
type conversion struct {
	cost  int
	built bool          // its build ended: it is in m.sess, or stopping
	gone  chan struct{} // closed once the session has stopped
}

// reserveConversion takes the slots a session needs before its encoder starts
// and holds them until the session stops: a seek may start the encoder again at
// any time. Like the session caps, an explicit Play may end the same user's
// older one, and nobody else's.
func (m *HLSSessionManager) reserveConversion(ctx context.Context, s *HLSSession, opts HLSStartOpts) error {
	for {
		wait, err := m.tryConversion(s, opts)
		if wait == nil || err != nil {
			return err
		}
		select {
		case <-wait:
		case <-ctx.Done():
			return ctx.Err()
		}
	}
}

// tryConversion returns what to wait for before trying again, nil when settled.
func (m *HLSSessionManager) tryConversion(s *HLSSession, opts HLSStartOpts) (wait <-chan struct{}, err error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.convert.slots <= 0 || opts.ConvertCost <= 0 || opts.AudioOnly {
		return nil, nil
	}
	// A replaced playback must not wait here: the one that replaced it is waiting
	// for this build to end.
	p, err := m.intentLocked(opts.Owner, opts.Playback)
	if err != nil {
		return nil, err
	}
	if p != nil {
		if wait := m.ownConversionLocked(opts.Playback); wait != nil {
			return wait, nil
		}
	}
	cost := min(opts.ConvertCost, m.convert.slots)
	used := 0
	for _, c := range m.converting {
		used += c.cost
	}
	if used+cost <= m.convert.slots {
		if m.converting == nil {
			m.converting = make(map[*HLSSession]*conversion)
		}
		s.playback = opts.Playback
		m.converting[s] = &conversion{cost: cost, gone: make(chan struct{})}
		return nil, nil
	}
	if wait := m.stoppingLocked(); wait != nil {
		return wait, nil
	}
	if id := m.conversionToReplaceLocked(p, used+cost-m.convert.slots); id != "" {
		events.HLSAdmissionEvent(events.HLSAdmitReplaced)
		return inBackground(m.retireLocked(id)), nil
	}
	if p != nil {
		p.busy = true
	}
	events.HLSAdmissionEvent(events.HLSAdmitRejectedCap)
	log.Printf("hls: refusing to convert %q: %d of %d conversion slots in use", s.Key, used, m.convert.slots)
	return nil, ErrTooManySessions
}

// inBackground runs fn to its end even if nobody waits for it any more.
func inBackground(fn func()) <-chan struct{} {
	done := make(chan struct{})
	go func() {
		defer close(done)
		fn()
	}()
	return done
}

// stoppingLocked is the end of something that may free slots without anyone
// having to give way, nil when there is nothing of the kind.
func (m *HLSSessionManager) stoppingLocked() <-chan struct{} {
	for s, c := range m.converting {
		if c.built && m.sess[s.Key] != s {
			return c.gone
		}
	}
	if m.draining != nil {
		return m.draining
	}
	return nil
}

// ownConversionLocked ends the conversion this same playback left behind: another
// audio track is another session, and the player reads only the last one.
func (m *HLSSessionManager) ownConversionLocked(playback string) <-chan struct{} {
	for s, c := range m.converting {
		if s.playback != playback {
			continue
		}
		if !c.built {
			// Another build, under another key: one runs per key, and the caller has
			// no slot yet.
			return m.starting[s.Key]
		}
		if m.sess[s.Key] == s {
			delete(m.sess, s.Key)
			go s.stop()
		}
		return c.gone
	}
	return nil
}

// conversionToReplaceLocked picks the oldest of the user's own older playbacks
// that are converting, and only when ending them all would free enough.
func (m *HLSSessionManager) conversionToReplaceLocked(p *playbackIntent, need int) string {
	if p == nil || p.passive {
		return ""
	}
	var victim string
	oldest, freed := p, 0
	for s, c := range m.converting {
		old := m.intents[s.playback]
		if old == nil || old.replaced || old.owner != p.owner || !old.before(p) {
			continue
		}
		freed += c.cost
		if old.before(oldest) {
			victim, oldest = s.playback, old
		}
	}
	if freed < need {
		return ""
	}
	return victim
}

// conversionBuiltLocked notes that the build of s ended, whatever became of it.
func (m *HLSSessionManager) conversionBuiltLocked(s *HLSSession) {
	if c := m.converting[s]; c != nil {
		c.built = true
	}
}

// releaseConversion must come after the session's directory is gone: whoever
// waits may be about to use the same one.
func (s *HLSSession) releaseConversion() {
	if s.mgr == nil {
		return
	}
	s.mgr.mu.Lock()
	defer s.mgr.mu.Unlock()
	if c := s.mgr.converting[s]; c != nil {
		delete(s.mgr.converting, s)
		close(c.gone)
	}
}
