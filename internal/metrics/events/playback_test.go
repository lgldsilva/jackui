package events

import "testing"

func TestPlaybackTimingValidation(t *testing.T) {
	for _, tc := range []struct {
		event, method string
		ms            float64
		valid         bool
	}{
		{"first_frame", "direct", 123, true}, {"buffer", "hls", 42, true}, {"buffer", "progressive", 23, true},
		{"first_frame", "file-path", 1, false}, {"buffer", "direct", -1, false}, {"arbitrary", "hls", 3, false}, {"buffer", "hls", 900001, false},
	} {
		if ObservePlayback(tc.event, tc.method, tc.ms) != tc.valid {
			t.Errorf("unexpected acceptance for %v", tc)
		}
	}
}
