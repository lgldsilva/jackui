package transcode

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"math"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

type clip struct {
	path        string
	bframes     int
	start       float64
	duration    float64
	keys, video []float64
}

func runTool(t testing.TB, name string, args ...string) string {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), 60*time.Second)
	defer cancel()
	var stderr bytes.Buffer
	cmd := exec.CommandContext(ctx, name, args...)
	cmd.Stderr = &stderr
	out, err := cmd.Output()
	if err != nil {
		t.Fatalf("%s: %v\n%s", name, err, stderr.String())
	}
	return string(out)
}

// packetTimes lists PTS values, sorted; keysOnly keeps the random access points.
func packetTimes(t *testing.T, path, stream string, keysOnly bool) []float64 {
	t.Helper()
	var out []float64
	for line := range strings.SplitSeq(runTool(t, "ffprobe", "-v", "error", "-select_streams", stream,
		"-show_entries", "packet=pts_time,flags", "-of", "csv=p=0", path), "\n") {
		f := strings.Split(line, ",")
		if v, err := strconv.ParseFloat(f[0], 64); err == nil && (!keysOnly || strings.Contains(f[1], "K")) {
			out = append(out, v)
		}
	}
	slices.Sort(out)
	return out
}

// makeClip encodes a small long file with uneven keyframes, then remuxes it.
func makeClip(t *testing.T, name string, bframes int, x264 string, remux ...string) clip {
	t.Helper()
	dir := t.TempDir()
	src := filepath.Join(dir, "src.mkv")
	runTool(t, "ffmpeg", "-v", "error", "-f", "lavfi", "-i", "testsrc2=size=160x120:rate=12:duration=200",
		"-f", "lavfi", "-i", "sine=frequency=440:sample_rate=48000:duration=200", "-c:v", "libx264", "-preset", "ultrafast",
		"-bf", strconv.Itoa(bframes), "-g", "120", "-sc_threshold", "0", "-force_key_frames", "3.5,20,20.25,33,61,140.5,190",
		"-x264-params", x264, "-c:a", "ac3", src)
	c := clip{path: filepath.Join(dir, name), bframes: min(bframes, 2)}
	args := append([]string{"-v", "error"}, remux...)
	runTool(t, "ffmpeg", append(args, "-i", src, "-c", "copy", c.path)...)
	format := strings.Split(strings.TrimSpace(runTool(t, "ffprobe", "-v", "error", "-show_entries", "format=start_time,duration", "-of", "csv=p=0", c.path)), ",")
	c.start, _ = strconv.ParseFloat(format[0], 64)
	c.duration, _ = strconv.ParseFloat(format[1], 64)
	c.keys, c.video = packetTimes(t, c.path, "v:0", true), packetTimes(t, c.path, "v:0", false)
	return c
}

func (c clip) opts(t *testing.T, m *HLSSessionManager, key string) HLSStartOpts {
	t.Helper()
	f, err := os.Open(c.path)
	if err != nil {
		t.Fatal(err)
	}
	info, err := f.Stat()
	if err != nil {
		t.Fatal(err)
	}
	playback := "p1-" + key
	if !m.RegisterPlayback("u1", playback) {
		t.Fatal("playback not registered")
	}
	return HLSStartOpts{
		Key: key, Playback: playback, Owner: "u1", Source: f, SourceSize: info.Size(), ForceVOD: true,
		KnownDurationSec: c.duration, VideoCodec: "copy",
		LongCopy: &LongCopySource{Path: c.path, Size: info.Size(), ModTime: info.ModTime(), BFrames: c.bframes, FPS: 12, StartTime: c.start},
	}
}

func newTestManager(t *testing.T) *HLSSessionManager {
	t.Helper()
	m, err := NewHLSManager(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(m.Stop)
	return m
}

func startSession(t *testing.T, m *HLSSessionManager, o HLSStartOpts) *HLSSession {
	t.Helper()
	s, err := m.GetOrStart(t.Context(), o)
	if err != nil {
		t.Fatal(err)
	}
	if err := s.WaitForMaster(t.Context(), 20*time.Second); err != nil {
		t.Fatal(err)
	}
	return s
}

func segment(t *testing.T, s *HLSSession, i int) string {
	t.Helper()
	s.EnsureSegment(i)
	p, err := s.WaitForSegment(t.Context(), segName(i), 20*time.Second)
	if err != nil {
		t.Fatalf("segment %d: %v", i, err)
	}
	return p
}

func segName(i int) string { return fmt.Sprintf("seg_%05d.ts", i) }

func joinSegments(t *testing.T, paths []string) string {
	t.Helper()
	out := filepath.Join(t.TempDir(), "joined.ts")
	var all []byte
	for _, p := range paths {
		b, err := os.ReadFile(p)
		if err != nil {
			t.Fatal(err)
		}
		all = append(all, b...)
	}
	if err := os.WriteFile(out, all, 0o600); err != nil {
		t.Fatal(err)
	}
	return out
}

func maxGap(v []float64) float64 {
	gap := 0.0
	for i := 1; i < len(v); i++ {
		gap = max(gap, v[i]-v[i-1])
	}
	return gap
}

// Whole playback with seeks: forward, to the end and back. The splice of the
// separate runs must hold exactly the source's frames, at the source's times.
func TestLongCopyKeepsEveryFrameAcrossSeeks(t *testing.T) {
	installFastCapsForTest(t)
	for _, tc := range []struct {
		name    string
		bframes int
		remux   []string
	}{
		{"b.mkv", 2, nil},
		{"nob.mkv", 0, nil},
		{"b.mp4", 2, nil},
		{"nob.mp4", 0, nil},
		{"late.mkv", 2, []string{"-itsoffset", "0.4"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			c := makeClip(t, tc.name, tc.bframes, "b-adapt=0", tc.remux...)
			m := newTestManager(t)
			s := startSession(t, m, c.opts(t, m, "k"))
			checkCopied(t, s, c)
		})
	}
}

func checkCopied(t *testing.T, s *HLSSession, c clip) {
	t.Helper()
	durations := s.SegmentDurations()
	n, total := len(durations), 0.0
	for _, d := range durations {
		total += d
		if d > copySegMax {
			t.Errorf("segment of %.1f s", d)
		}
	}
	if n == 0 || !s.IsVOD() || math.Abs(total-c.duration) > 0.01 {
		t.Fatalf("not a full copied VOD: %d segments, %.2f of %.2f s", n, total, c.duration)
	}
	paths := make([]string, n)
	for _, i := range append([]int{0, 1, n * 3 / 4, n - 1, n / 2}, sequence(n)...) {
		paths[i] = segment(t, s, i)
	}
	offset := s.spec.long.offset
	joined := joinSegments(t, paths)
	got := packetTimes(t, joined, "v:0", false)
	if len(got) != len(c.video) {
		t.Fatalf("frames = %d, want %d", len(got), len(c.video))
	}
	for i := range got {
		if d := got[i] - offset - (c.video[i] - c.start); math.Abs(d) > 0.002 {
			t.Fatalf("frame %d is %.3f s off", i, d)
		}
	}
	audio := packetTimes(t, joined, "a:0", false)
	if gap := maxGap(audio); gap > 1024.0/48000+0.03 {
		t.Errorf("audio gap of %.3f s", gap)
	}
	if lag := audio[0] - got[0]; math.Abs(lag) > 0.06 {
		t.Errorf("audio starts %.3f s from the video", lag)
	}
	alone := strings.TrimSpace(runTool(t, "ffprobe", "-v", "error", "-count_frames", "-select_streams", "v:0",
		"-show_entries", "stream=nb_read_frames", "-of", "default=nk=1:nw=1", paths[n/2]))
	if frames, _ := strconv.Atoi(strings.Fields(alone)[0]); frames < 12 {
		t.Errorf("a lone segment decodes %q frames", alone)
	}
}

func sequence(n int) []int {
	out := make([]int, n)
	for i := range out {
		out[i] = i
	}
	return out
}

func TestLongCopyRefusals(t *testing.T) {
	installFastCapsForTest(t)
	c := makeClip(t, "a.mkv", 2, "b-adapt=0")
	for name, change := range map[string]func(*HLSStartOpts){
		"no login":      func(o *HLSStartOpts) { o.Playback = "legacy" },
		"unknown rate":  func(o *HLSStartOpts) { o.LongCopy.FPS = 0 },
		"too big":       func(o *HLSStartOpts) { o.LongCopy.Size = longCopyMaxBytes + 1 },
		"not H.264":     func(o *HLSStartOpts) { o.VideoCodec = "" },
		"no such file":  func(o *HLSStartOpts) { o.LongCopy.Path += ".gone" },
		"torrent":       func(o *HLSStartOpts) { o.LongCopy = nil },
		"short of keys": func(o *HLSStartOpts) { o.KnownDurationSec = 185 },
	} {
		t.Run(name, func(t *testing.T) {
			m := newTestManager(t)
			o := c.opts(t, m, "k")
			change(&o)
			s, err := m.GetOrStart(t.Context(), o)
			if err != nil {
				t.Fatal(err)
			}
			if s.SegmentDurations() != nil || s.CopiesVideo() || !s.IsVOD() {
				t.Fatalf("copied anyway: %+v", s.spec)
			}
		})
	}
}

// With an open GOP every frame is there, but Chromium stops with a decoding error
// right after a seek: such a file is converted before anyone gets the playlist.
func TestLongCopyConvertsOpenGOP(t *testing.T) {
	installFastCapsForTest(t)
	for _, name := range []string{"open.mkv", "open.mp4"} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			c := makeClip(t, name, 2, "b-adapt=0:open-gop=1")
			m := newTestManager(t)
			o := c.opts(t, m, "k")
			s := startSession(t, m, o)
			if s.SegmentDurations() != nil || s.CopiesVideo() || s.CopyFailed() {
				t.Fatal("still copying")
			}
			if until, bad := m.copyFailures.get(o.LongCopy.contentKey()); !bad || !until.IsZero() {
				t.Fatalf("not refused for good: %v, %v", bad, until)
			}
		})
	}
}

func TestReadFailureRefusesTheCopyOnlyForAWhile(t *testing.T) {
	installFastCapsForTest(t)
	c := makeClip(t, "a.mkv", 0, "b-adapt=0")
	m := newTestManager(t)
	o := c.opts(t, m, "k")
	key := o.LongCopy.contentKey()
	copies := func() bool { return m.planLongCopy(t.Context(), o, true, c.duration) != nil }
	m.refuseCopy(key, io.ErrUnexpectedEOF)
	if until, _ := m.copyFailures.get(key); until.IsZero() || copies() {
		t.Fatalf("until %v", until)
	}
	m.copyFailures.put(key, time.Now().Add(-time.Second))
	if !copies() {
		t.Fatal("never tried again")
	}
	m.refuseCopy(key, diverged("x"))
	if copies() {
		t.Fatal("a file that does not suit was tried again")
	}
}

func TestEnsureSegmentIgnoresANegativeIndex(t *testing.T) {
	installFastCapsForTest(t)
	c := makeClip(t, "a.mkv", 0, "b-adapt=0")
	m := newTestManager(t)
	s := startSession(t, m, c.opts(t, m, "k"))
	gen := s.gen
	s.EnsureSegment(-1)
	if s.gen != gen || s.CopyFailed() {
		t.Fatal("relaunched")
	}
}

// The index says one thing and the stream another, from the first segment on:
// the viewer gets a conversion without noticing.
func TestLongCopyFallsBackBeforeThePlaylist(t *testing.T) {
	installFastCapsForTest(t)
	c := makeClip(t, "a.mkv", 2, "b-adapt=0")
	m := newTestManager(t)
	o := c.opts(t, m, "k")
	m.keyframes.cache.put(o.LongCopy.contentKey(), sequenceOf(0, 5, 40))
	s := startSession(t, m, o)
	if s.SegmentDurations() != nil || s.CopiesVideo() || s.CopyFailed() || m.PlaybackStatus("u1", o.Playback) != "active" {
		t.Fatalf("still copying: %+v", s.spec)
	}
	segment(t, s, 0)
	if _, bad := m.copyFailures.get(o.LongCopy.contentKey()); !bad {
		t.Fatal("the failure was forgotten")
	}
}

func sequenceOf(first, step float64, n int) []float64 {
	out := make([]float64, n)
	for i := range out {
		out[i] = first + step*float64(i)
	}
	return out
}

func TestLongCopyFailsForGoodDuringPlayback(t *testing.T) {
	installFastCapsForTest(t)
	c := makeClip(t, "a.mkv", 2, "b-adapt=0")
	m := newTestManager(t)
	o := c.opts(t, m, "k")
	keys, err := m.keyframes.times(t.Context(), o.LongCopy)
	if err != nil {
		t.Fatal(err)
	}
	wrong := slices.Clone(keys)
	for i := range wrong {
		if wrong[i] > 60 {
			wrong[i] += 0.3
		}
	}
	m.keyframes.cache.put(o.LongCopy.contentKey(), wrong)
	s := startSession(t, m, o)
	good := segment(t, s, 1)
	bad := len(s.SegmentDurations()) - 3
	s.EnsureSegment(bad)
	if _, err := s.WaitForSegment(t.Context(), segName(bad), 20*time.Second); err == nil {
		t.Fatal("served a segment that does not match the playlist")
	}
	if m.PlaybackStatus("u1", o.Playback) != "copy_failed" {
		t.Fatalf("status %q", m.PlaybackStatus("u1", o.Playback))
	}
	s.EnsureSegment(bad)
	if !s.isClosed() || !fileHasData(good) {
		t.Fatal("a failed copy was relaunched or lost what it had")
	}
	again := startSession(t, m, reopen(t, c, o))
	if again == s || again.CopiesVideo() {
		t.Fatal("asking for the playlist again must convert")
	}
}

func reopen(t *testing.T, c clip, o HLSStartOpts) HLSStartOpts {
	t.Helper()
	f, err := os.Open(c.path)
	if err != nil {
		t.Fatal(err)
	}
	o.Source = f
	return o
}

func TestLongCopyWaitsForThePlayerAndResumes(t *testing.T) {
	installFastCapsForTest(t)
	c := makeClip(t, "a.mkv", 0, "b-adapt=0")
	m := newTestManager(t)
	s := startSession(t, m, c.opts(t, m, "k"))
	plan := s.longPlan()
	settled := waitSettled(t, s)
	if ahead := plan.startOf(settled + 1); ahead < copyAheadSec || ahead > copyAheadSec+copySegMax || s.isClosed() {
		t.Fatalf("stopped at %.0f s, closed=%v", ahead, s.isClosed())
	}
	gen := s.gen
	if _, err := s.WaitForSegment(t.Context(), segName(settled), time.Second); err != nil {
		t.Fatal(err)
	}
	if _, err := s.WaitForSegment(t.Context(), segName(plan.segments()-1), 20*time.Second); err != nil || s.gen != gen {
		t.Fatalf("did not go on by itself: %v", err)
	}
}

// waitSettled waits for a copy to run as far ahead as it may, and then for it to
// stay there: a pause on the way is only a slow machine.
func waitSettled(t *testing.T, s *HLSSession) int {
	t.Helper()
	plan := s.longPlan()
	s.mu.Lock()
	limit := plan.startOf(s.lastRequested) + copyAheadSec
	s.mu.Unlock()
	last, same := -1, 0
	for range 400 {
		time.Sleep(50 * time.Millisecond)
		if hi := s.highestSeg(); hi != last || plan.startOf(hi+1) <= limit {
			last, same = hi, 0
			continue
		}
		if same++; same == 12 {
			return last
		}
	}
	t.Fatalf("never settled: segment %d", last)
	return 0
}

// Resuming near the end right after opening must not copy the whole file first.
func TestLongCopyResumesFarAheadAtOnce(t *testing.T) {
	installFastCapsForTest(t)
	c := makeClip(t, "a.mkv", 0, "b-adapt=0")
	m := newTestManager(t)
	s := startSession(t, m, c.opts(t, m, "k"))
	far := len(s.SegmentDurations()) - 2
	segment(t, s, far)
	s.mu.Lock()
	start := s.startSeg
	s.mu.Unlock()
	if start != far {
		t.Fatalf("served by the run that started at %d", start)
	}
}

// Seeking and stopping while ffmpeg is held back must not hang.
func TestLongCopySeekAndStopWhileHeldBack(t *testing.T) {
	installFastCapsForTest(t)
	c := makeClip(t, "a.mkv", 0, "b-adapt=0")
	m := newTestManager(t)
	o := c.opts(t, m, "k")
	s := startSession(t, m, o)
	waitSettled(t, s)
	if err := s.RestartAt(3); err != nil {
		t.Fatal(err)
	}
	waitSettled(t, s)
	m.ReleasePlayback("u1", o.Playback)
	s.mu.Lock()
	done := s.done
	s.mu.Unlock()
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("ffmpeg supervisor did not end")
	}
	if left, _ := filepath.Glob(filepath.Join(s.Dir, "*")); len(left) != 0 {
		t.Fatalf("left behind: %v", left)
	}
}

type stuckIndex struct{ release chan struct{} }

func (f stuckIndex) ReadAt([]byte, int64) (int, error) { <-f.release; return 0, io.ErrUnexpectedEOF }
func (f stuckIndex) Close() error                      { return nil }

func TestStuckIndexNeitherHangsNorPilesUp(t *testing.T) {
	installFastCapsForTest(t)
	c := makeClip(t, "a.mkv", 0, "b-adapt=0")
	old := keyframeWait
	keyframeWait = 100 * time.Millisecond
	t.Cleanup(func() { keyframeWait = old })
	m := newTestManager(t)
	o := c.opts(t, m, "k")
	release := make(chan struct{})
	var opened atomic.Int32
	o.LongCopy.open = func(string) (indexFile, error) { opened.Add(1); return stuckIndex{release}, nil }
	for range 3 {
		if _, err := m.keyframes.times(t.Context(), o.LongCopy); !errors.Is(err, context.DeadlineExceeded) {
			t.Fatalf("err = %v", err)
		}
	}
	if s := startSession(t, m, o); s.CopiesVideo() || opened.Load() != 1 {
		t.Fatalf("copies=%v opened=%d", s.CopiesVideo(), opened.Load())
	}
	close(release)
}

// Losing the request keeps the session; releasing the playback ends it. Neither
// holds up another user.
func TestLongCopyCancelledWhileProving(t *testing.T) {
	installFastCapsForTest(t)
	c := makeClip(t, "a.mkv", 0, "b-adapt=0")
	for _, release := range []bool{false, true} {
		m := newTestManager(t)
		o := c.opts(t, m, "k")
		slow := &slowSource{ReadSeeker: o.Source, delay: make(chan struct{})}
		o.Source = slow
		ctx, cancel := context.WithCancel(t.Context())
		type result struct {
			s   *HLSSession
			err error
		}
		got := make(chan result, 1)
		go func() { s, err := m.GetOrStart(ctx, o); got <- result{s, err} }()
		time.Sleep(300 * time.Millisecond)
		if release {
			go m.ReleasePlayback("u1", o.Playback)
		} else {
			cancel()
		}
		select {
		case r := <-got:
			if (r.err != nil) != release {
				t.Fatalf("release=%v: %v", release, r.err)
			}
		case <-time.After(5 * time.Second):
			t.Fatal("still waiting for the first segment")
		}
		cancel()
		close(slow.delay)
		if !release {
			if s := startSession(t, m, reopen(t, c, o)); !s.CopiesVideo() || s.gen != 1 {
				t.Fatalf("the running copy was not reused: gen %d", s.gen)
			}
		}
	}
}

type slowSource struct {
	io.ReadSeeker
	delay chan struct{}
}

func (s *slowSource) Read(p []byte) (int, error) { <-s.delay; return s.ReadSeeker.Read(p) }
