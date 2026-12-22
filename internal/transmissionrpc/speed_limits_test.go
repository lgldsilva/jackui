package transmissionrpc

import (
	"errors"
	"testing"

	"github.com/lgldsilva/jackui/internal/streamer"
)

// Regression: setting (or disabling) one direction reset the other to unlimited.
func TestSessionSpeedLimits_OneDirectionKeepsTheOther(t *testing.T) {
	for name, tc := range map[string]struct {
		args     map[string]interface{}
		down, up int64
	}{
		"only down":         {map[string]interface{}{keySpeedLimitDown: float64(8)}, 8 * 1000, 222},
		"only up":           {map[string]interface{}{keySpeedLimitUp: float64(8)}, 111, 8 * 1000},
		"disable down":      {map[string]interface{}{keySpeedLimitDownEn: false}, 0, 222},
		"disabled value":    {map[string]interface{}{keySpeedLimitUp: float64(8), keySpeedLimitUpEn: false}, 111, 0},
		"enabled, no value": {map[string]interface{}{keySpeedLimitDownEn: true}, 111, 222},
		"unrelated":         {map[string]interface{}{keyStartAdded: true}, 111, 222},
	} {
		t.Run(name, func(t *testing.T) {
			s := streamer.NewForTesting()
			s.SetRateLimits(111, 222)
			h := NewHandler(nil, s, nil, "/data", "/data", "", nil)
			if r := h.methodSessionSet(tc.args); r.Result != "success" {
				t.Fatalf("session-set: %q", r.Result)
			}
			if down, up := s.RateLimits(); down != tc.down || up != tc.up {
				t.Errorf("limits = %d/%d, want %d/%d", down, up, tc.down, tc.up)
			}
		})
	}
}

// With a saver wired, RPC goes through the persisted base and reports a failed save.
func TestSpeedLimits_GoThroughSaver(t *testing.T) {
	s := streamer.NewForTesting()
	h := NewHandler(nil, s, nil, "/data", "/data", "", nil)
	var saved []*int64
	var saveErr error
	h.SetRateLimitSaver(func(down, up *int64) error {
		saved = append(saved, down, up)
		return saveErr
	})

	if r := h.methodGroupSet(map[string]interface{}{"name": "Default", keySpeedLimitUp: float64(16), keySpeedLimitUpEn: true}); r.Result != "success" {
		t.Fatalf("group-set: %q", r.Result)
	}
	if len(saved) != 2 || saved[0] != nil || saved[1] == nil || *saved[1] != 16*1000 {
		t.Errorf("saver got %v", saved)
	}
	if down, up := s.RateLimits(); down != 0 || up != 0 {
		t.Errorf("RPC bypassed the saver: live = %d/%d", down, up)
	}

	saveErr = errors.New("disk full")
	args := map[string]interface{}{"name": "Default", keySpeedLimitDown: float64(16), keySpeedLimitDownEn: true, keySeedQueueSize: float64(77)}
	if r := h.methodGroupSet(args); r.Result == "success" {
		t.Error("group-set claimed success after a failed save")
	}
	if r := h.methodSessionSet(args); r.Result == "success" || h.seedQueueSize == 77 {
		t.Errorf("session-set after a failed save: %q, queue=%d", r.Result, h.seedQueueSize)
	}
}

func TestParseKbps_HugeValueDoesNotWrap(t *testing.T) {
	if got := parseKbps(map[string]interface{}{"x": 1e300}, "x"); got != streamer.MaxRateLimit+1 {
		t.Errorf("parseKbps(1e300) = %d", got)
	}
}

func wantSpeed(t *testing.T, h *Handler, down, up int64, downOn, upOn bool) {
	t.Helper()
	group := h.methodGroupGet(nil).Arguments["group"].([]interface{})[0].(map[string]interface{})
	for name, got := range map[string]map[string]interface{}{"session-get": h.methodSessionGet("").Arguments, "group-get": group} {
		if got[keySpeedLimitDown] != down || got[keySpeedLimitDownEn] != downOn || got[keySpeedLimitUp] != up || got[keySpeedLimitUpEn] != upOn {
			t.Errorf("%s = down %v (%v) up %v (%v), want %d (%v) and %d (%v)", name, got[keySpeedLimitDown], got[keySpeedLimitDownEn],
				got[keySpeedLimitUp], got[keySpeedLimitUpEn], down, downOn, up, upOn)
		}
	}
}

// Limits are stored in bytes/s and reported in the kB/s they are set with.
func TestSpeedLimits_ReportedInKB(t *testing.T) {
	s := streamer.NewForTesting()
	s.SetRateLimits(5_000_000, 400)
	h := NewHandler(nil, s, nil, "/data", "/data", "", nil)
	wantSpeed(t, h, 5000, 1, true, true)
	// The configured base is reported, not a scheduled window's cap.
	h.SetRateLimitReader(func() (int64, int64) { return 0, 8_000 })
	wantSpeed(t, h, 0, 8, false, true)
}

// The limit and its enabled flag are two settings: each one omitted keeps its value.
func TestSpeedLimits_LimitAndFlagAreApart(t *testing.T) {
	s := streamer.NewForTesting()
	h := NewHandler(nil, s, nil, "/data", "/data", "", nil)
	step := func(args map[string]interface{}, live, kBps int64, on bool) {
		t.Helper()
		if r := h.methodSessionSet(args); r.Result != "success" {
			t.Fatalf("session-set: %q", r.Result)
		}
		if down, _ := s.RateLimits(); down != live {
			t.Errorf("%v: live cap = %d, want %d", args, down, live)
		}
		wantSpeed(t, h, kBps, 0, on, false)
	}
	step(map[string]interface{}{keySpeedLimitDownEn: true}, 0, 0, false) // no limit known yet
	step(map[string]interface{}{keySpeedLimitDown: float64(700)}, 0, 700, false)
	step(map[string]interface{}{keySpeedLimitDownEn: true}, 700_000, 700, true)
	step(map[string]interface{}{keySpeedLimitDownEn: false}, 0, 700, false)
	step(map[string]interface{}{keySpeedLimitDownEn: true}, 700_000, 700, true)
	step(map[string]interface{}{keySpeedLimitDown: float64(0)}, 700_000, 700, true) // cannot block all transfer
}

// Enabling what is enabled must not round a cap set elsewhere in bytes/s.
func TestSpeedLimits_NoChangeKeepsTheExactCap(t *testing.T) {
	s := streamer.NewForTesting()
	s.SetRateLimits(1<<20, 0)
	h := NewHandler(nil, s, nil, "/data", "/data", "", nil)
	h.SetRateLimitSaver(func(_, _ *int64) error { t.Error("saved an unchanged limit"); return nil })
	h.methodSessionSet(map[string]interface{}{keySpeedLimitDownEn: true, keySpeedLimitUpEn: false})
}
