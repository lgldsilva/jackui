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
		wait()
		if err := ctx.Err(); err != nil {
			return err
		}
	}
}

// tryConversion returns what to wait for before trying again, nil when settled.
func (m *HLSSessionManager) tryConversion(s *HLSSession, opts HLSStartOpts) (wait func(), err error) {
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
	cost := min(opts.ConvertCost, m.convert.slots)
	used := 0
	for _, c := range m.converting {
		used += c
	}
	if used+cost <= m.convert.slots {
		if m.converting == nil {
			m.converting = make(map[*HLSSession]int)
		}
		s.playback = opts.Playback
		m.converting[s] = cost
		return nil, nil
	}
	if p != nil {
		if wait := m.ownConversionLocked(opts.Playback); wait != nil {
			return wait, nil
		}
	}
	if ch := m.draining; ch != nil { // something is stopping and may free enough
		return func() { <-ch }, nil
	}
	if id := m.conversionToReplaceLocked(p, used+cost-m.convert.slots); id != "" {
		events.HLSAdmissionEvent(events.HLSAdmitReplaced)
		return m.retireLocked(id), nil
	}
	if p != nil {
		p.busy = true
	}
	events.HLSAdmissionEvent(events.HLSAdmitRejectedCap)
	log.Printf("hls: refusing to convert %q: %d of %d conversion slots in use", s.Key, used, m.convert.slots)
	return nil, ErrTooManySessions
}

// ownConversionLocked ends the conversion this same playback left behind: another
// audio track is another session, and the player reads only the last one.
func (m *HLSSessionManager) ownConversionLocked(playback string) func() {
	for s := range m.converting {
		if s.playback != playback {
			continue
		}
		if m.sess[s.Key] == s {
			delete(m.sess, s.Key)
			return s.stop
		}
		if ch := m.starting[s.Key]; ch != nil {
			return func() { <-ch }
		}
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
	for s, cost := range m.converting {
		old := m.intents[s.playback]
		if old == nil || old.replaced || old.owner != p.owner || !old.before(p) {
			continue
		}
		freed += cost
		if old.before(oldest) {
			victim, oldest = s.playback, old
		}
	}
	if freed < need {
		return ""
	}
	return victim
}

func (s *HLSSession) releaseConversion() {
	if s.mgr == nil {
		return
	}
	s.mgr.mu.Lock()
	delete(s.mgr.converting, s)
	s.mgr.mu.Unlock()
}
