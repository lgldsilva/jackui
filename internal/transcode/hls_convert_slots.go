package transcode

import (
	"cmp"
	"context"
	"log"
	"os"
	"slices"

	"github.com/lgldsilva/jackui/internal/metrics/events"
)

// convertLimits bounds the conversion of video on a node whose processor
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
	asked := opts.Variant.Height
	if opts.ConvertCost <= 0 || m.convert.height <= 0 || (asked > 0 && asked < m.convert.height) {
		return asked
	}
	return m.convert.height
}

// SingleRendition reports that this node has no capacity for a master playlist:
// every quality and every separate audio track of one is another encoder, and the
// player would be refused the second by its own first.
func (m *HLSSessionManager) SingleRendition() bool {
	if m == nil {
		return false
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.convert.slots > 0
}

// conversion is one session's hold on the slots, from before its encoder starts
// until stop() is through with it.
type conversion struct {
	cost  int             // 0 once the slots passed to another session
	built bool            // its build ended: it is in m.sess, or stopping
	after []chan struct{} // the ends of the sessions it took the place of
	gone  chan struct{}   // closed once the session has stopped
}

// reserveConversion takes the slots a session needs before its encoder starts
// and holds them until the session stops: a seek may start the encoder again at
// any time. Like the session caps, an explicit Play may end the same user's
// older one, and nobody else's. Slots pass straight from one session to the next,
// so nobody else gets them while the old one stops.
func (m *HLSSessionManager) reserveConversion(ctx context.Context, s *HLSSession, opts HLSStartOpts) error {
	waited := false
	for {
		wait, err := m.tryConversion(s, opts)
		if err != nil {
			return err
		}
		if wait == nil {
			break
		}
		waited = true
		select {
		case <-wait:
		case <-ctx.Done():
			return ctx.Err()
		}
	}
	if !waited {
		return nil
	}
	// An old session of the same key took the directory with it.
	// #nosec G301 -- media/cache dir, as in buildSession
	return os.MkdirAll(s.Dir, 0o755)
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
	if c := m.converting[s]; c != nil {
		return c.predecessor(), nil
	}
	old, building := m.predecessorsLocked(p, s.Key, opts.Playback)
	if building != nil {
		return building, nil
	}
	cost := min(opts.ConvertCost, m.convert.slots)
	need := cost - m.convert.slots
	for x, c := range m.converting {
		if !slices.Contains(old, x) {
			need += c.cost
		}
	}
	if need > 0 {
		if wait := m.stoppingLocked(); wait != nil {
			return wait, nil
		}
		replaced := m.replaceConversionsLocked(p, need)
		if replaced == nil {
			return nil, m.refuseConversionLocked(p, s.Key)
		}
		old = append(old, replaced...)
	}
	s.playback = opts.Playback
	c := &conversion{cost: cost, gone: make(chan struct{}), after: m.takeOverLocked(old)}
	if m.converting == nil {
		m.converting = make(map[*HLSSession]*conversion)
	}
	m.converting[s] = c
	return c.predecessor(), nil
}

// predecessor is the end of a session this one still has to wait for.
func (c *conversion) predecessor() <-chan struct{} {
	for _, gone := range c.after {
		select {
		case <-gone:
		default:
			return gone
		}
	}
	return nil
}

// predecessorsLocked lists the sessions the new one replaces whatever the load:
// the one this same playback left behind (another audio track is another session,
// and the player reads only the last one) and one of the same key, that is of the
// same directory, still stopping. While the former is being built, building ends
// with it.
func (m *HLSSessionManager) predecessorsLocked(p *playbackIntent, key, playback string) (old []*HLSSession, building <-chan struct{}) {
	for x, c := range m.converting {
		switch {
		case p != nil && x.playback == playback && !c.built:
			// Under another key: one build runs per key, and the caller holds nothing.
			return nil, m.starting[x.Key]
		case p != nil && x.playback == playback, c.built && x.Key == key:
			old = append(old, x)
		}
	}
	return old, nil
}

// takeOverLocked ends the sessions, leaves them without slots and returns what
// marks their end. What they were waiting for themselves counts too.
func (m *HLSSessionManager) takeOverLocked(old []*HLSSession) (after []chan struct{}) {
	for _, x := range old {
		c := m.converting[x]
		c.cost = 0
		after = append(append(after, c.after...), c.gone)
		if m.sess[x.Key] == x {
			delete(m.sess, x.Key)
			go x.stop()
		}
	}
	return after
}

// stoppingLocked is the end of something that may free slots without anyone
// having to give way, nil when there is nothing of the kind.
func (m *HLSSessionManager) stoppingLocked() <-chan struct{} {
	for x, c := range m.converting {
		if c.cost > 0 && c.built && m.sess[x.Key] != x {
			return c.gone
		}
	}
	if m.draining != nil {
		return m.draining
	}
	return nil
}

func (m *HLSSessionManager) refuseConversionLocked(p *playbackIntent, key string) error {
	if p != nil {
		p.busy = true
	}
	events.HLSAdmissionEvent(events.HLSAdmitRejectedCap)
	log.Printf("hls: refusing to convert %q: no free slot", key)
	return ErrTooManySessions
}

// replaceConversionsLocked retires the user's own older playbacks, oldest first,
// until enough is free. nil, and nothing retired, when that cannot be reached.
func (m *HLSSessionManager) replaceConversionsLocked(p *playbackIntent, need int) (ended []*HLSSession) {
	if p == nil || p.passive {
		return nil
	}
	var older []*HLSSession
	freed := 0
	for x, c := range m.converting {
		if i := m.intents[x.playback]; c.cost > 0 && i != nil && !i.replaced && i.owner == p.owner && i.before(p) {
			older = append(older, x)
			freed += c.cost
		}
	}
	if freed < need {
		return nil
	}
	slices.SortFunc(older, func(a, b *HLSSession) int {
		return cmp.Compare(m.intents[a.playback].order, m.intents[b.playback].order)
	})
	for _, x := range older {
		if need <= 0 {
			break
		}
		need -= m.converting[x].cost
		ended = append(ended, x)
		if !m.intents[x.playback].replaced {
			events.HLSAdmissionEvent(events.HLSAdmitReplaced)
			go m.retireLocked(x.playback)()
		}
	}
	return ended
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
