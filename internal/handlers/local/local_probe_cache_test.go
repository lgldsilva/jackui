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
	oldFn, oldWait, oldLong := localProbeFn, localProbeWait, localProbeLongWait
	localProbeFn, localProbeWait = fn, 30*time.Millisecond
	t.Cleanup(func() { localProbeFn, localProbeWait, localProbeLongWait = oldFn, oldWait, oldLong })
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

// A slow drive says nothing about the codecs: a file that would be converted
// waits for the answer, while an MP4 starts playing after the short wait.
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
	p, mkv := mediaFile(t, "a.mkv"), map[string]bool{"mkv": true}
	if r := localPlayVideoResp(context.Background(), false, p, "M", "a.mp4", "", mkv); r.Reason != "probe_failed_safe_ext" {
		t.Fatalf("mp4: got %+v", r)
	}
	localProbeLongWait = time.Millisecond
	if r := localPlayVideoResp(context.Background(), false, p, "M", "a.mkv", "", mkv); r.Kind != "hls" || r.Reason != "probe_failed" {
		t.Fatalf("no answer at all: got %+v", r)
	}
	localProbeLongWait = 5 * time.Second
	time.AfterFunc(3*localProbeWait, func() { close(release) })
	if r := localPlayVideoResp(context.Background(), false, p, "M", "a.mkv", "", mkv); r.Kind != "direct" || r.VCodec != "h264" {
		t.Fatalf("mkv after the short wait: got %+v", r)
	}
}

// The real ffprobe prints "{}" and exits 1 for a file it cannot read.
func TestUnreadableFileIsNotRememberedAsCompatible(t *testing.T) {
	dir, count := t.TempDir(), filepath.Join(t.TempDir(), "count")
	script := "#!/bin/sh\necho x >> " + count + "\necho '{ }'\nexit 1\n"
	if err := os.WriteFile(filepath.Join(dir, "ffprobe"), []byte(script), 0o700); err != nil { // #nosec G306 -- test executable
		t.Fatal(err)
	}
	t.Setenv("PATH", dir+string(os.PathListSeparator)+os.Getenv("PATH"))
	p := mediaFile(t, "a.mkv")
	for range 2 {
		r := localPlayVideoResp(context.Background(), false, p, "M", "a.mkv", "", map[string]bool{"mkv": true})
		if r.Kind != "hls" || r.Reason != "probe_failed" {
			t.Fatalf("got %+v", r)
		}
	}
	if b, _ := os.ReadFile(count); len(b) != 4 {
		t.Fatalf("ffprobe runs = %d, want 2", len(b)/2)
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

// iOS always gets HLS, but the playlist needs the codecs to copy the video.
func TestForcedHLSWaitsForTheProbe(t *testing.T) {
	stubProbe(t, func(context.Context, string) (streamer.ProbeResult, error) {
		time.Sleep(3 * localProbeWait)
		return streamer.ProbeResult{VideoCodec: "h264", Container: "matroska"}, nil
	})
	localProbeLongWait = 5 * time.Second
	p := mediaFile(t, "a.mkv")
	if r := localPlayVideoResp(context.Background(), true, p, "M", "a.mkv", "", nil); r.Kind != "hls" || r.Reason != "client_forced" {
		t.Fatalf("got %+v", r)
	}
	if got, err := probeLocalFile(context.Background(), p); err != nil || got.VideoCodec != "h264" {
		t.Fatalf("the playlist still has to probe: %+v, %v", got, err)
	}
}
