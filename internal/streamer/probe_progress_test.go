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

func TestFailedProbeSamplesActiveFile(t *testing.T) {
	s := NewForTesting()
	tor := newTestTorrent(t)
	key := hashKey{hash: tor.InfoHash()}
	s.active[key.hash] = &entry{t: tor}
	probeCacheMu.Lock()
	probeFailures[key] = probeFailure{completed: -1, expires: probeNow().Add(probeFailureTTL)}
	probeCacheMu.Unlock()
	defer func() {
		probeCacheMu.Lock()
		delete(probeFailures, key)
		probeCacheMu.Unlock()
	}()
	s.refreshFailedProbe(key)
	s.refreshFailedProbe(key)
	want := tor.Files()[0].BytesCompleted()
	probeCacheMu.Lock()
	got, ok := probeFailures[key]
	probeCacheMu.Unlock()
	if !ok || got.completed != want {
		t.Fatalf("unchanged file should retain failure with %d bytes, got %+v", want, got)
	}
}
