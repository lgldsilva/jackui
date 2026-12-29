package transcode

import (
	"errors"
	"testing"
)

func TestTrackSwitchAtSessionCap(t *testing.T) {
	for _, caps := range [][2]int{{1, 0}, {0, 1}, {1, 1}} {
		m := newTestManager(t)
		m.SetSessionLimits(caps[0], caps[1])
		m.SetConvertLimits(480, 2)
		m.RegisterPlayback("u1", "p1-film")
		opts := HLSStartOpts{Owner: "u1", Playback: "p1-film", ConvertCost: 1}
		first, err := m.claimSession(t.Context(), "a", opts)
		if err != nil || first.build == nil {
			t.Fatal(err)
		}
		old := &HLSSession{Key: "a", spec: &encodeSpec{}, mgr: m}
		_, _ = m.finishBuild("a", opts, old, nil)
		opts.AudioTrack = 2
		switching, err := m.claimSession(t.Context(), "b", opts)
		if err != nil || switching.build == nil {
			t.Fatalf("caps %v: switch refused: %v", caps, err)
		}
		if caps[0] == 1 {
			m.RegisterPlayback("u2", "p1-other")
			_, err = m.claimSession(t.Context(), "c", HLSStartOpts{Owner: "u2", Playback: "p1-other"})
			if !errors.Is(err, ErrTooManySessions) {
				t.Errorf("other owner during switch: %v", err)
			}
		}
		_, _ = m.finishBuild("b", opts, nil, ErrTooManySessions)
		if got, err := m.PeekPlayback("a", "u1", "p1-film"); err != nil || got != old {
			t.Fatalf("failed switch lost original session: %v", err)
		}
	}
}

func TestLateTrackDuringBuild(t *testing.T) {
	m := newTestManager(t)
	m.SetConvertLimits(480, 2)
	m.RegisterPlayback("u1", "p1-film")
	opts := HLSStartOpts{Owner: "u1", Playback: "p1-film", ConvertCost: 1, AudioTrack: 2}
	claim, err := m.claimSession(t.Context(), "b", opts)
	if err != nil || claim.build == nil {
		t.Fatal(err)
	}
	defer m.finishBuild("b", opts, nil, ErrManagerStopped)
	if got := m.PlaybackStatus(opts.Owner, opts.Playback); got != "starting" {
		t.Fatal(got)
	}
	_, err = m.PeekPlayback("a", opts.Owner, opts.Playback)
	if !errors.Is(err, ErrTrackReplaced) {
		t.Errorf("old segment was treated as a recoverable miss: %v", err)
	}
	opts.Segment = true
	if _, err := m.claimSession(t.Context(), "a", opts); err == nil {
		t.Error("a segment that missed before the switch was allowed to rebuild the old track")
	}
	if same, err := m.claimSession(t.Context(), "b", opts); err != nil || same.wait == nil {
		t.Fatalf("current segment must join its build: %v", err)
	}
}

func TestTrackSwitchLeavesOneSession(t *testing.T) {
	m := newTestManager(t)
	m.SetSessionLimits(1, 1)
	m.SetConvertLimits(480, 2)
	m.RegisterPlayback("u1", "p1-film")
	opts := HLSStartOpts{Owner: "u1", Playback: "p1-film", ConvertCost: 1}
	for _, key := range []string{"a", "b", "a"} {
		claim, err := m.claimSession(t.Context(), key, opts)
		if err != nil || claim.build == nil {
			t.Fatalf("claim %s: %v", key, err)
		}
		if claim.cleanup != nil {
			claim.cleanup()
		}
		next := &HLSSession{Key: key, spec: &encodeSpec{}, mgr: m}
		if _, err := m.finishBuild(key, opts, next, nil); err != nil {
			t.Fatal(err)
		}
		m.mu.Lock()
		if len(m.sess) != 1 || m.sess[key] != next || m.ownerCountLocked("u1") != 1 {
			t.Errorf("switch to %s did not hand off exactly one slot", key)
		}
		m.mu.Unlock()
	}
}

func TestTrackSwitchWaitsForOldCopy(t *testing.T) {
	m := newTestManager(t)
	m.SetConvertLimits(480, 2)
	m.RegisterPlayback("u1", "p1-film")
	opts := HLSStartOpts{Owner: "u1", Playback: "p1-film", ConvertCost: 1, VideoCodec: "copy"}
	src := &slowClose{closing: make(chan struct{}), gate: make(chan struct{})}
	if _, err := m.claimSession(t.Context(), "a", opts); err != nil {
		t.Fatal(err)
	}
	_, _ = m.finishBuild("a", opts, &HLSSession{Key: "a", mgr: m, source: src}, nil)
	if _, err := m.claimSession(t.Context(), "b", opts); err != nil {
		close(src.gate)
		t.Fatal(err)
	}
	done := make(chan struct{})
	go func() {
		defer close(done)
		_, _ = m.finishBuild("b", opts, &HLSSession{Key: "b", mgr: m}, nil)
	}()
	select {
	case <-src.closing:
	case <-done:
		close(src.gate)
		t.Fatal("previous copy not closed")
	}
	back, err := m.claimSession(t.Context(), "a", opts)
	close(src.gate)
	<-done
	if err != nil || back.wait == nil || back.build != nil {
		t.Fatalf("reused the directory during teardown: %+v, %v", back, err)
	}
	select {
	case <-back.wait:
	default:
		t.Error("switch did not wake the next playlist")
	}
}

func TestTrackSwitchCountsOnce(t *testing.T) {
	m := newTestManager(t)
	m.SetSessionLimits(2, 2)
	m.SetConvertLimits(480, 2)
	m.RegisterPlayback("u1", "p1-film")
	opts := HLSStartOpts{Owner: "u1", Playback: "p1-film", ConvertCost: 1}
	_, _ = m.claimSession(t.Context(), "a", opts)
	_, _ = m.finishBuild("a", opts, &HLSSession{Key: "a", mgr: m}, nil)
	_, _ = m.claimSession(t.Context(), "b", opts)
	defer m.finishBuild("b", opts, nil, ErrManagerStopped)
	m.RegisterPlayback("u2", "p1-other")
	other := HLSStartOpts{Owner: "u2", Playback: "p1-other", ConvertCost: 1}
	claim, err := m.claimSession(t.Context(), "c", other)
	if err != nil || claim.build == nil {
		t.Fatalf("switch occupied the other viewer's free slot: %v", err)
	}
	_, _ = m.finishBuild("c", other, nil, ErrManagerStopped)
}
