package local

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/lgldsilva/jackui/internal/streamer"
)

func stubProbe(t *testing.T, fn func(context.Context, string) (streamer.ProbeResult, error)) {
	t.Helper()
	oldFn, oldWait := localProbeFn, localProbeWait
	localProbeFn, localProbeWait = fn, 30*time.Millisecond
	t.Cleanup(func() { localProbeFn, localProbeWait = oldFn, oldWait })
}

func mediaFile(t *testing.T, name string) string {
	t.Helper()
	p := filepath.Join(t.TempDir(), name)
	if err := os.WriteFile(p, []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	return p
}

func TestProbeIsSharedAndRemembered(t *testing.T) {
	var calls atomic.Int32
	stubProbe(t, func(context.Context, string) (streamer.ProbeResult, error) {
		calls.Add(1)
		time.Sleep(5 * time.Millisecond)
		return streamer.ProbeResult{VideoCodec: "h264"}, nil
	})
	p := mediaFile(t, "a.mkv")
	var wg sync.WaitGroup
	for range 5 {
		wg.Go(func() {
			if r, err := probeLocalFile(context.Background(), p); err != nil || r.VideoCodec != "h264" {
				t.Errorf("probe = %+v, %v", r, err)
			}
		})
	}
	wg.Wait()
	if _, err := cachedLocalProbe(context.Background(), p); err != nil || calls.Load() != 1 {
		t.Fatalf("calls = %d, err = %v; want one probe for every reader", calls.Load(), err)
	}
	if err := os.WriteFile(p, []byte("replaced"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := probeLocalFile(context.Background(), p); err != nil || calls.Load() != 2 {
		t.Fatalf("calls = %d after the file changed, want 2 (%v)", calls.Load(), err)
	}
}

func TestProbeFailureIsNotRemembered(t *testing.T) {
	var calls atomic.Int32
	stubProbe(t, func(context.Context, string) (streamer.ProbeResult, error) {
		calls.Add(1)
		return streamer.ProbeResult{}, errors.New("broken")
	})
	p := mediaFile(t, "a.mkv")
	for range 2 {
		if _, err := probeLocalFile(context.Background(), p); err == nil {
			t.Fatal("want an error")
		}
	}
	if calls.Load() != 2 {
		t.Fatalf("calls = %d, want 2", calls.Load())
	}
}

// A slow drive says nothing about the codecs: the browser that can open the
// container gets the file itself, and the probe goes on for the next reader.
func TestSlowProbeDoesNotForceConversion(t *testing.T) {
	release := make(chan struct{})
	stubProbe(t, func(ctx context.Context, _ string) (streamer.ProbeResult, error) {
		select {
		case <-release:
			return streamer.ProbeResult{VideoCodec: "h264", Container: "matroska"}, nil
		case <-ctx.Done():
			return streamer.ProbeResult{}, ctx.Err()
		}
	})
	p := mediaFile(t, "a.mkv")
	mkv := map[string]bool{"mkv": true}
	for _, tc := range []struct {
		name, kind, reason string
		caps               map[string]bool
	}{
		{"a.mkv", "direct", "probe_slow", mkv},
		{"a.mkv", "hls", "probe_slow", nil},
		{"a.avi", "hls", "probe_slow", mkv},
		{"a.mp4", "direct", "probe_failed_safe_ext", nil},
	} {
		r := localPlayVideoResp(context.Background(), false, p, "M", tc.name, "", tc.caps)
		if r.Kind != tc.kind || r.Reason != tc.reason {
			t.Errorf("%s caps=%v: got %s/%s, want %s/%s", tc.name, tc.caps, r.Kind, r.Reason, tc.kind, tc.reason)
		}
	}
	close(release)
	localProbeWait = 5 * time.Second
	if r := localPlayVideoResp(context.Background(), false, p, "M", "a.mkv", "", mkv); r.Kind != "direct" || r.VCodec != "h264" {
		t.Fatalf("the abandoned probe was lost: %+v", r)
	}
}

func TestBrokenFileStillConverts(t *testing.T) {
	stubProbe(t, func(context.Context, string) (streamer.ProbeResult, error) {
		return streamer.ProbeResult{}, errors.New("broken")
	})
	r := localPlayVideoResp(context.Background(), false, mediaFile(t, "a.mkv"), "M", "a.mkv", "", map[string]bool{"mkv": true})
	if r.Kind != "hls" || r.Reason != "probe_failed" {
		t.Fatalf("got %+v", r)
	}
}

func TestCancelledCallerStartsNoProbe(t *testing.T) {
	var calls atomic.Int32
	stubProbe(t, func(context.Context, string) (streamer.ProbeResult, error) {
		calls.Add(1)
		return streamer.ProbeResult{}, nil
	})
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := probeLocalFile(ctx, mediaFile(t, "a.mkv")); !errors.Is(err, context.Canceled) || calls.Load() != 0 {
		t.Fatalf("err = %v, calls = %d", err, calls.Load())
	}
}
