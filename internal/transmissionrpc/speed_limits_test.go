package transmissionrpc

import (
	"errors"
	"testing"

	"github.com/lgldsilva/jackui/internal/streamer"
)

const kbpsUnit = 1024 / 8

// Regression: setting (or disabling) one direction reset the other to unlimited.
func TestSessionSpeedLimits_OneDirectionKeepsTheOther(t *testing.T) {
	for name, tc := range map[string]struct {
		args     map[string]interface{}
		down, up int64
	}{
		"only down":         {map[string]interface{}{keySpeedLimitDown: float64(8)}, 8 * kbpsUnit, 222},
		"only up":           {map[string]interface{}{keySpeedLimitUp: float64(8)}, 111, 8 * kbpsUnit},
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

	if r := h.methodGroupSet(map[string]interface{}{"name": "Default", keySpeedLimitUp: float64(16)}); r.Result != "success" {
		t.Fatalf("group-set: %q", r.Result)
	}
	if len(saved) != 2 || saved[0] != nil || saved[1] == nil || *saved[1] != 16*kbpsUnit {
		t.Errorf("saver got %v", saved)
	}
	if down, up := s.RateLimits(); down != 0 || up != 0 {
		t.Errorf("RPC bypassed the saver: live = %d/%d", down, up)
	}

	saveErr = errors.New("disk full")
	args := map[string]interface{}{"name": "Default", keySpeedLimitDown: float64(16), keySeedQueueSize: float64(77)}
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
