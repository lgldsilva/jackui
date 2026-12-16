package streamer

import (
	"testing"
	"time"
)

func TestProbeRetryAfterProgress(t *testing.T) {
	now := time.Now()
	f := probeFailure{expires: now.Add(probeFailureTTL), completed: 100}
	if f.recovered(now, 4<<20) || f.recovered(now.Add(6*time.Second), 100) {
		t.Fatal("retry storm")
	}
	if !f.recovered(now.Add(6*time.Second), 100+(1<<20)) {
		t.Fatal("progress ignored")
	}
}
