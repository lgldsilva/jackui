package transcode

import (
	"context"
	"errors"
	"testing"
	"time"
)

func startIntent(t *testing.T, m *HLSSessionManager, owner, id, key string) *HLSSession {
	t.Helper()
	if !m.RegisterPlayback(owner, id) {
		t.Fatal("registration failed")
	}
	s, err := m.GetOrStart(context.Background(), HLSStartOpts{Owner: owner, Playback: id, Key: key, KnownDurationSec: 60, Source: &fakeSource{}})
	if err != nil {
		t.Fatal(err)
	}
	return s
}

func TestPriorityGroupsAndLastPlayWins(t *testing.T) {
	stubCaps(t)
	m := lifecycleManager(t)
	defer m.Stop()
	m.SetSessionLimits(3, 0)
	first := startIntent(t, m, "u1", "p1-a", "a")
	startIntent(t, m, "u1", "p1-a", "audio")
	startIntent(t, m, "u1", "p1-b", "b")
	if _, err := m.PeekPlayback(first.Key, "u1", "p1-a"); err != nil {
		t.Fatal(err)
	}
	startIntent(t, m, "u1", "p1-c", "c")
	if m.PlaybackStatus("u1", "p1-a") != "replaced" || m.PlaybackStatus("u1", "p1-b") != "active" || len(m.sess) != 2 {
		t.Fatal("wrong group replaced")
	}
	if m.RegisterPlayback("u1", "p1-a") {
		t.Fatal("re-registration resurrected replaced session")
	}
	src := &fakeSource{}
	_, err := m.GetOrStart(context.Background(), HLSStartOpts{Owner: "u1", Playback: "p1-a", Key: "a", Source: src})
	if !errors.Is(err, ErrPlaybackReplaced) || !src.closed.Load() {
		t.Fatalf("late playlist %v", err)
	}
	m.ReleasePlayback("u1", "p1-b")
	if len(m.sess) != 1 || m.PlaybackStatus("u1", "p1-b") != "replaced" {
		t.Fatal("release did not stop group")
	}
}

func TestPriorityProtectOtherOwnerAndRejectLateRequests(t *testing.T) {
	stubCaps(t)
	m := lifecycleManager(t)
	defer m.Stop()
	m.SetSessionLimits(1, 1)
	if m.RegisterPlayback("u0", "p1-anon") || m.RegisterPlayback("", "p1-none") {
		t.Fatal("unknown owner")
	}
	m.RegisterPlayback("u1", "p1-old")
	s := startIntent(t, m, "u1", "p1-live", "a")
	if m.RegisterPlayback("u2", "p1-live") {
		t.Fatal("registered another owner's ID")
	}
	m.ReleasePlayback("u2", "p1-live")
	if _, err := m.PeekPlayback(s.Key, "u2", "p1-live"); err == nil {
		t.Fatal("cross owner lookup")
	}
	m.RegisterPlayback("u2", "p1-new")
	for _, o := range []HLSStartOpts{
		{Owner: "u2", Playback: "p1-new", Key: "b"},
		{Owner: "u1", Playback: "p1-old", Key: "c"},
		{Owner: "u1", Key: "legacy"},
	} {
		o.Source = &fakeSource{}
		if _, err := m.GetOrStart(context.Background(), o); !errors.Is(err, ErrTooManySessions) {
			t.Fatalf("admission err=%v", err)
		}
	}
	if m.PlaybackStatus("u2", "p1-new") != "busy" || m.PlaybackStatus("u1", "p1-live") != "active" {
		t.Fatal("incorrect status")
	}
}

func TestPriorityCancelPendingAndRejectFinish(t *testing.T) {
	stubCaps(t)
	m := lifecycleManager(t)
	defer m.Stop()
	m.SetSessionLimits(1, 1)
	m.RegisterPlayback("u1", "p1-old")
	m.RegisterPlayback("u1", "p1-new")
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	old := HLSStartOpts{Owner: "u1", Playback: "p1-old", Key: "pending"}
	m.mu.Lock()
	oldctx := m.reserveBuildLocked(ctx, old.Key, old)
	m.mu.Unlock()
	done := make(chan error, 1)
	go func() {
		<-oldctx.Done()
		_, err := m.finishBuild(old.Key, old, &HLSSession{Key: old.Key, Dir: t.TempDir()}, nil)
		done <- err
	}()
	_, err := m.GetOrStart(ctx, HLSStartOpts{Owner: "u1", Playback: "p1-new", Key: "new", Source: &fakeSource{}, KnownDurationSec: 60})
	if err != nil {
		t.Fatal(err)
	}
	if err := <-done; !errors.Is(err, ErrPlaybackReplaced) {
		t.Fatal(err)
	}
	if m.PlaybackStatus("u1", "p1-new") != "active" || len(m.sess) != 1 {
		t.Fatal("newest lost")
	}
}

func TestPriorityPassiveAndStaleIDs(t *testing.T) {
	stubCaps(t)
	m := lifecycleManager(t)
	defer m.Stop()
	m.SetSessionLimits(1, 1)
	startIntent(t, m, "u1", "p1-live", "a")
	if !m.RegisterPassivePlayback("u1", "p1-auto") {
		t.Fatal("failed registration")
	}
	if _, err := m.GetOrStart(context.Background(), HLSStartOpts{Owner: "u1", Playback: "p1-auto", Key: "auto", Source: &fakeSource{}}); !errors.Is(err, ErrTooManySessions) {
		t.Fatalf("autoplay %v", err)
	}
	if m.PlaybackStatus("u1", "p1-live") != "active" || m.PlaybackEncoder("u1", "p1-live") != "libx264" || m.PlaybackMode("u1", "p1-live") != "cpu" {
		t.Fatal("missing active session details")
	}
	m.mu.Lock()
	m.pruneIntentsLocked(time.Now().Add(2 * time.Hour))
	m.mu.Unlock()
	if _, err := m.GetOrStart(context.Background(), HLSStartOpts{Owner: "u1", Playback: "p1-auto", Key: "auto", Source: &fakeSource{}}); !errors.Is(err, ErrPlaybackReplaced) {
		t.Fatalf("expired ID %v", err)
	}
}

func TestPriorityLoweredCapDoesNotEvict(t *testing.T) {
	stubCaps(t)
	m := lifecycleManager(t)
	defer m.Stop()
	m.SetSessionLimits(2, 2)
	startIntent(t, m, "u1", "p1-first", "a")
	startIntent(t, m, "u1", "p1-second", "b")
	m.SetSessionLimits(1, 1)
	m.RegisterPlayback("u1", "p1-third")
	_, err := m.GetOrStart(context.Background(), HLSStartOpts{Owner: "u1", Playback: "p1-third", Key: "c", Source: &fakeSource{}})
	if !errors.Is(err, ErrTooManySessions) || len(m.sess) != 2 {
		t.Fatal("replacement would exceed lowered cap")
	}
}

func TestPriorityRefusedRenditionAndGPUReclaim(t *testing.T) {
	stubCaps(t)
	m := lifecycleManager(t)
	defer m.Stop()
	m.SetSessionLimits(1, 0)
	s := startIntent(t, m, "u1", "p1-play", "a")
	s.mu.Lock()
	s.LastAccess = time.Now().Add(-time.Minute)
	s.holdsGPUSlot = true
	s.mu.Unlock()
	if m.reclaimIdleGPUSlot() {
		t.Fatal("stole managed session")
	}
	s.mu.Lock()
	s.holdsGPUSlot = false
	s.mu.Unlock()
	_, err := m.GetOrStart(context.Background(), HLSStartOpts{Owner: "u1", Playback: "p1-play", Key: "audio", Source: &fakeSource{}})
	if !errors.Is(err, ErrTooManySessions) || m.PlaybackStatus("u1", "p1-play") != "busy" {
		t.Fatal("refused audio hidden by active session")
	}
}

func TestPriorityExplicitBeforeLaterPassiveManifest(t *testing.T) {
	stubCaps(t)
	m := lifecycleManager(t)
	defer m.Stop()
	m.SetSessionLimits(1, 0)
	if !m.RegisterPlayback("u1", "p1-click") || !m.RegisterPassivePlayback("u1", "p1-next") {
		t.Fatal("register")
	}
	startIntent(t, m, "u1", "p1-next", "next")
	startIntent(t, m, "u1", "p1-click", "click")
	if m.PlaybackStatus("u1", "p1-next") != "replaced" {
		t.Fatal("passive playback won")
	}
}

func TestPriorityRefusedRungKeepsPlayback(t *testing.T) {
	stubCaps(t)
	rung := func(id, key string, height int) HLSStartOpts {
		return HLSStartOpts{Owner: "u1", Playback: id, Key: key, KnownDurationSec: 60, Variant: Variant{Height: height}, Source: &fakeSource{}}
	}
	for name, c := range map[string]struct {
		next HLSStartOpts
		want string
	}{
		"another quality":           {rung("p1-play", "v1", 720), "active"},
		"another track, same rung":  {rung("p1-play", "v0-a2", 1080), "busy"},
		"audio rendition":           {HLSStartOpts{Owner: "u1", Playback: "p1-play", Key: "ao1", AudioOnly: true, Source: &fakeSource{}}, "busy"},
		"quality of another player": {rung("p1-other", "v1", 720), "busy"},
	} {
		t.Run(name, func(t *testing.T) {
			m := lifecycleManager(t)
			defer m.Stop()
			m.SetSessionLimits(1, 0)
			m.RegisterPlayback("u1", "p1-other") // older, so it may not displace p1-play
			m.RegisterPlayback("u1", "p1-play")
			if _, err := m.GetOrStart(t.Context(), rung("p1-play", "v0", 1080)); err != nil {
				t.Fatal(err)
			}
			if _, err := m.GetOrStart(t.Context(), c.next); !errors.Is(err, ErrTooManySessions) {
				t.Fatalf("admission err=%v", err)
			}
			if got := m.PlaybackStatus("u1", c.next.Playback); got != c.want {
				t.Fatalf("status %q, want %q", got, c.want)
			}
		})
	}
}

func TestPriorityRungRefusedWhileFirstIsStarting(t *testing.T) {
	m := lifecycleManager(t)
	defer m.Stop()
	m.SetSessionLimits(1, 0)
	m.RegisterPlayback("u1", "p1-play")
	first := HLSStartOpts{Owner: "u1", Playback: "p1-play", Key: "v0", Variant: Variant{Height: 1080}}
	m.mu.Lock()
	m.reserveBuildLocked(t.Context(), first.Key, first)
	m.mu.Unlock()
	second := HLSStartOpts{Owner: "u1", Playback: "p1-play", Key: "v1", Variant: Variant{Height: 720}, Source: &fakeSource{}}
	if _, err := m.GetOrStart(t.Context(), second); !errors.Is(err, ErrTooManySessions) {
		t.Fatalf("admission err=%v", err)
	}
	if got := m.PlaybackStatus("u1", "p1-play"); got != "starting" {
		t.Fatalf("status %q", got)
	}
	if _, err := m.finishBuild(first.Key, first, nil, errors.New("gone")); err == nil {
		t.Fatal("build must fail")
	}
}

func TestPriorityRefusedRungKeepsEarlierAudioRefusal(t *testing.T) {
	stubCaps(t)
	m := lifecycleManager(t)
	defer m.Stop()
	m.SetSessionLimits(1, 0)
	m.RegisterPlayback("u1", "p1-play")
	opts := HLSStartOpts{Owner: "u1", Playback: "p1-play", Key: "v0", KnownDurationSec: 60, Variant: Variant{Height: 1080}, Source: &fakeSource{}}
	if _, err := m.GetOrStart(t.Context(), opts); err != nil {
		t.Fatal(err)
	}
	for _, refused := range []HLSStartOpts{
		{Owner: "u1", Playback: "p1-play", Key: "ao1", AudioOnly: true, Source: &fakeSource{}},
		{Owner: "u1", Playback: "p1-play", Key: "v1", Variant: Variant{Height: 720}, Source: &fakeSource{}},
	} {
		if _, err := m.GetOrStart(t.Context(), refused); !errors.Is(err, ErrTooManySessions) {
			t.Fatalf("%s: %v", refused.Key, err)
		}
		if got := m.PlaybackStatus("u1", "p1-play"); got != "busy" {
			t.Fatalf("after %s: %q", refused.Key, got)
		}
	}
}
