package transcode

import (
	"context"
	"errors"
	"strings"
	"time"

	"github.com/lgldsilva/jackui/internal/metrics/events"
)

// ErrPlaybackReplaced is terminal. A fresh explicit Play must use a new ID.
var ErrPlaybackReplaced = errors.New("hls: playback has ended")

// ErrTrackReplaced refuses a late segment without ending the playback.
var ErrTrackReplaced = errors.New("session replaced by another track")

type playbackIntent struct {
	track                             string // desired effective key on a single-rendition node
	owner                             string
	order                             uint64
	at                                time.Time
	replaced, busy, admitted, passive bool
}

type pendingPlayback struct {
	previous *HLSSession
	id       string
	height   int // ABR rung being built, 0 = none
	cancel   context.CancelFunc
}

// Unknown IDs in the managed namespace are never implicitly admitted, even
// after a restart or expiration. Older clients retain their original URLs.
func managedPlayback(id string) bool { return strings.HasPrefix(id, "p1-") }

// RegisterPlayback records server order, without starting or evicting an encoder.
// A repeated POST is idempotent and cannot advance the original intent.
func (m *HLSSessionManager) RegisterPlayback(owner, id string) bool {
	return m.registerPlayback(owner, id, true)
}

// RegisterPassivePlayback allows autoplay to use a free slot, but never displace another play.
func (m *HLSSessionManager) RegisterPassivePlayback(owner, id string) bool {
	return m.registerPlayback(owner, id, false)
}

func (m *HLSSessionManager) registerPlayback(owner, id string, explicit bool) bool {
	if owner == "" || owner == "u0" || !managedPlayback(id) || len(id) <= 3 || len(id) > 64 {
		return false
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.stopped {
		return false
	}
	if p := m.intents[id]; p != nil {
		return p.owner == owner && !p.replaced
	}
	if len(m.intents) >= 8192 {
		return false
	}
	if m.intents == nil {
		m.intents = make(map[string]*playbackIntent)
	}
	m.intentOrder++
	m.intents[id] = &playbackIntent{owner: owner, order: m.intentOrder, at: time.Now(), admitted: !explicit, passive: !explicit}
	return true
}

func (m *HLSSessionManager) pruneIntentsLocked(now time.Time) {
	for id, p := range m.intents {
		if now.Sub(p.at) > time.Hour && m.liveLocked(id) == "" {
			delete(m.intents, id)
		}
	}
}

func (m *HLSSessionManager) liveLocked(id string) string {
	for _, s := range m.sess {
		if s.playback == id {
			return "active"
		}
	}
	for _, p := range m.pending {
		if p.id == id {
			return "starting"
		}
	}
	return ""
}

// PlaybackStatus is private to the owner, including while a build is pending.
func (m *HLSSessionManager) PlaybackStatus(owner, id string) string {
	m.mu.Lock()
	defer m.mu.Unlock()
	p := m.intents[id]
	if p == nil || p.owner != owner {
		return "unknown"
	}
	if p.replaced {
		return "replaced"
	}
	if p.busy {
		return "busy"
	}
	for _, s := range m.sess {
		if s.playback == id && s.CopyFailed() {
			return "copy_failed"
		}
	}
	if state := m.liveLocked(id); state != "" {
		return state
	}
	return "ready"
}

func (m *HLSSessionManager) playbackVideo(owner, id string) *HLSSession {
	m.mu.Lock()
	defer m.mu.Unlock()
	if !managedPlayback(id) {
		return nil
	}
	for _, s := range m.sess {
		if s.playback == id && s.owner == owner && s.spec != nil && !s.spec.audioOnly {
			return s
		}
	}
	return nil
}

func (m *HLSSessionManager) PlaybackEncoder(owner, id string) string {
	if s := m.playbackVideo(owner, id); s != nil {
		s.mu.Lock()
		defer s.mu.Unlock()
		return sessionEncoder(s)
	}
	return ""
}

func (m *HLSSessionManager) PlaybackMode(owner, id string) string {
	if s := m.playbackVideo(owner, id); s != nil {
		return s.PlaybackMode()
	}
	return ""
}

// ReleasePlayback is deliberately narrower than CloseForHash.
func (m *HLSSessionManager) ReleasePlayback(owner, id string) {
	m.mu.Lock()
	p := m.intents[id]
	if p == nil || p.owner != owner || p.replaced {
		m.mu.Unlock()
		return
	}
	drain := m.retireLocked(id)
	m.mu.Unlock()
	drain()
}

// retireLocked fences stale playlists before cancelling builders. New
// admissions wait for teardown outside the manager lock. Existing streams
// keep serving segments throughout. Concurrent releases form a drain chain.
func (m *HLSSessionManager) retireLocked(id string) func() {
	m.intents[id].replaced = true
	var sessions []*HLSSession
	var builds []chan struct{}
	for k, s := range m.sess {
		if s.playback == id {
			delete(m.sess, k)
			sessions = append(sessions, s)
		}
	}
	for k, b := range m.pending {
		if b.id == id {
			b.cancel()
			builds = append(builds, m.starting[k])
		}
	}
	prior, done := m.draining, make(chan struct{})
	m.draining = done
	return func() {
		for _, s := range sessions {
			s.stop()
		}
		for _, ch := range builds {
			<-ch
		}
		if prior != nil {
			<-prior
		}
		m.mu.Lock()
		if m.draining == done {
			m.draining = nil
		}
		close(done)
		m.mu.Unlock()
	}
}

func (p *playbackIntent) before(other *playbackIntent) bool {
	if p.passive != other.passive {
		return p.passive
	}
	return p.order < other.order
}

// Only the first admission for a newer explicit Play can preempt. Requests
// for more ABR variants, playlist reloads and seeks cannot evict anyone.
func (m *HLSSessionManager) replacementLocked(p *playbackIntent) string {
	if p == nil || p.admitted || p.busy {
		return ""
	}
	total, owned := m.sessionCountLocked(), m.ownerCountLocked(p.owner)
	// Live limits may have been lowered. Do not evict a group if the node
	// already exceeds its quota.
	if (m.maxSessions > 0 && total > m.maxSessions) || (m.maxPerOwner > 0 && owned > m.maxPerOwner) {
		return ""
	}
	if (m.maxSessions <= 0 || total < m.maxSessions) && (m.maxPerOwner <= 0 || owned < m.maxPerOwner) {
		return ""
	}
	var victim string
	lowest := p
	consider := func(id string) {
		if old := m.intents[id]; old != nil && old.owner == p.owner && old.before(lowest) && !old.replaced {
			victim, lowest = id, old
		}
	}
	for _, s := range m.sess {
		consider(s.playback)
	}
	for _, b := range m.pending {
		consider(b.id)
	}
	return victim
}

func (s *HLSSession) matchesPlayback(owner, id string) bool {
	if !managedPlayback(s.playback) && !managedPlayback(id) {
		return true
	}
	return s.playback == id && s.owner == owner
}

func (m *HLSSessionManager) intentLocked(owner, id string) (*playbackIntent, error) {
	if !managedPlayback(id) {
		return nil, nil
	}
	p := m.intents[id]
	if p == nil || p.owner != owner || p.replaced {
		return nil, ErrPlaybackReplaced
	}
	return p, nil
}

func (m *HLSSessionManager) reserveBuildLocked(ctx context.Context, key string, opts HLSStartOpts) context.Context {
	m.starting[key] = make(chan struct{})
	if m.startingOwner != nil {
		m.startingOwner[key] = opts.Owner
	}
	var previous *HLSSession
	if p := m.intents[opts.Playback]; p != nil {
		if m.singleTrackLocked(opts) && !opts.Segment {
			if old := m.sess[p.track]; old != nil && old.matchesPlayback(opts.Owner, opts.Playback) {
				previous = old
			}
			p.track = key
		}
		p.admitted = true
		p.busy = false
	}
	if m.pending == nil {
		m.pending = make(map[string]pendingPlayback)
	}
	ctx, cancel := context.WithCancel(ctx)
	m.pending[key] = pendingPlayback{id: opts.Playback, height: opts.Variant.Height, cancel: cancel, previous: previous}
	return ctx
}

func (m *HLSSessionManager) singleTrackLocked(opts HLSStartOpts) bool {
	return m.convert.slots > 0 && opts.ConvertCost > 0 && !opts.AudioOnly
}

// Legacy per-owner eviction must not remove a priority-managed session.
// Managed requests use intent order exclusively, never LastAccess.
func (m *HLSSessionManager) admitIntentLocked(opts HLSStartOpts, p *playbackIntent) (*HLSSession, error) {
	owner := opts.Owner
	if p == nil {
		return m.admitLocked(owner)
	}
	// One outstanding build per playback, so only this switch can claim
	// the current track's slot. Conversion capacity is checked separately.
	if m.singleTrackLocked(opts) && !opts.Segment {
		if old := m.sess[p.track]; old != nil && old.matchesPlayback(owner, opts.Playback) {
			return nil, nil
		}
	}
	if (m.maxSessions > 0 && m.sessionCountLocked() >= m.maxSessions) || (m.maxPerOwner > 0 && m.ownerCountLocked(owner) >= m.maxPerOwner) {
		if !m.hasOtherRungLocked(opts) {
			p.busy = true
		}
		events.HLSAdmissionEvent(events.HLSAdmitRejectedCap)
		return nil, ErrTooManySessions
	}
	return nil, nil
}

// hasOtherRungLocked reports that opts only asks for one more quality of a
// playback that already has another. Safari tries the rungs of a master while it
// plays the first: refusing one must not end the video on screen. A refused audio
// track still counts as busy, because without it the playback is silent.
func (m *HLSSessionManager) hasOtherRungLocked(opts HLSStartOpts) bool {
	want := opts.Variant.Height
	if want <= 0 || opts.AudioOnly {
		return false
	}
	for _, s := range m.sess {
		if s.playback == opts.Playback && s.spec != nil && s.spec.variantHeight > 0 && s.spec.variantHeight != want {
			return true
		}
	}
	for _, b := range m.pending {
		if b.id == opts.Playback && b.height > 0 && b.height != want {
			return true
		}
	}
	return false
}
