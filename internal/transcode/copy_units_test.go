package transcode

import (
	"bytes"
	"encoding/binary"
	"errors"
	"math"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"testing"

	"github.com/lgldsilva/jackui/internal/fftest"
)

func TestKeyframeIndexMatchesFFprobe(t *testing.T) {
	installFastCapsForTest(t)
	for _, tc := range []struct {
		name  string
		remux []string
	}{
		{"a.mkv", nil},
		{"late.mkv", []string{"-itsoffset", "0.4"}},
		{"a.mp4", nil},
		{"b.mp4", []string{"-itsoffset", "0.4"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			c := makeClip(t, tc.name, 2, "b-adapt=0", tc.remux...)
			b, err := os.ReadFile(c.path)
			if err != nil {
				t.Fatal(err)
			}
			got, err := readKeyframes(bytes.NewReader(b), int64(len(b)))
			if err != nil || len(got) != len(c.keys) {
				t.Fatalf("%d keyframes, want %d (%v)", len(got), len(c.keys), err)
			}
			for i := range got {
				if math.Abs(got[i]-c.keys[i]) > 0.0015 {
					t.Fatalf("keyframe %d at %.4f, want %.4f", i, got[i], c.keys[i])
				}
			}
			for cut := 1; cut < len(b); cut += len(b)/40 + 1 { // truncated files must only fail
				_, _ = readKeyframes(bytes.NewReader(b[:cut]), int64(len(b)))
				_, _ = readKeyframes(bytes.NewReader(b[:cut]), int64(cut))
			}
		})
	}
}

func tinyFile(t testing.TB, name string, args ...string) []byte {
	t.Helper()
	fftest.Require(t, "ffmpeg")
	path := filepath.Join(t.TempDir(), name)
	runTool(t, "ffmpeg", append(append([]string{"-v", "error", "-f", "lavfi", "-i", "color=size=32x32:rate=2:duration=9",
		"-c:v", "libx264", "-preset", "ultrafast", "-g", "8", "-pix_fmt", "yuv420p"}, args...), path)...)
	b, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return b
}

// A small file may hold an index made to exhaust memory when read naively.
func TestHostileIndexStaysCheap(t *testing.T) {
	box := func(kind string, data []byte) []byte {
		return append(append(binary.BigEndian.AppendUint32(nil, uint32(len(data)+8)), kind...), data...)
	}
	filler := bytes.Repeat(box("free", nil), 2<<20)
	mp4 := append(box("ftyp", nil), box("moov", filler)...)
	var ids []byte
	for i := range 1 << 20 {
		ids = append(ids, 0x20|byte(i>>16), byte(i>>8), byte(i), 0x80)
	}
	var l mkvLayout
	for name, read := range map[string]func(){
		"mp4 boxes": func() { _, _ = readKeyframes(bytes.NewReader(mp4), int64(len(mp4))) },
		"mkv ids":   func() { l.take(mkvElement{id: mkvInfo, data: ids}) },
	} {
		var before, after runtime.MemStats
		runtime.ReadMemStats(&before)
		read()
		runtime.ReadMemStats(&after)
		if used := after.TotalAlloc - before.TotalAlloc; used > 40<<20 {
			t.Errorf("%s: %d MB allocated", name, used>>20)
		}
	}
	keys := mp4Full(0, keyframesMax+1, slices.Repeat([]uint32{1}, keyframesMax+1)...)
	stbl := box("stbl", append(box("stss", keys), box("stts", mp4Full(0, 1, 1<<30, 1))...))
	mdhd := box("mdhd", append(make([]byte, 12), 0, 0, 3, 0xE8, 0, 0, 0, 0))
	if got := mp4TrackKeyframes(box("mdia", append(mdhd, box("minf", stbl)...)), 1000); got != nil {
		t.Errorf("kept %d keyframes", len(got))
	}
}

func FuzzReadKeyframes(f *testing.F) {
	f.Add([]byte("\x1aE\xdf\xa3\x80\x18S\x80g\x8a\x16T\xaek\x85\xae\x83\xd7\x81\x01"))
	f.Add([]byte("\x00\x00\x00\x08ftyp\x00\x00\x00\x10moov\x00\x00\x00\x08trak"))
	f.Add([]byte("\x00\x00\x00\x08ftyp\x00\x00\x00\x01moov\xff\xff\xff\xff\xff\xff\xff\xff"))
	for _, name := range []string{"a.mkv", "a.mp4"} {
		f.Add(tinyFile(f, name))
	}
	f.Fuzz(func(t *testing.T, b []byte) {
		if len(b) == 0 {
			return
		}
		keys, _ := readKeyframes(bytes.NewReader(b), int64(len(b)))
		if p, err := planCopy(keys, 0, 100); err == nil && p.segments() == 0 {
			t.Fatal("empty plan accepted")
		}
	})
}

func FuzzSplitTS(f *testing.F) {
	f.Add(bytes.Repeat([]byte{0x47}, tsPacket*3))
	f.Add(append([]byte{0x47, 0x40, 0, 0x10, 0xFF}, make([]byte, 183)...))
	f.Add(tinyFile(f, "a.ts", "-output_ts_offset", "0.1", "-muxdelay", "0", "-muxpreload", "0", "-mpegts_flags", "+pat_pmt_at_frames"))
	dir := f.TempDir()
	f.Fuzz(func(_ *testing.T, b []byte) {
		s := &tsSplitter{dir: dir, plan: &copyPlan{starts: []float64{0, 4}, end: 8}, published: func(int) error { return nil }}
		_ = s.run(bytes.NewReader(b))
		s.discard()
	})
}

func TestPlanCopy(t *testing.T) {
	for _, tc := range []struct {
		name          string
		keys          []float64
		start, length float64
		want          []float64 // nil = refused
	}{
		{"x264 defaults", []float64{0, 3.504, 13.931, 24.358}, 0, 30, []float64{0, 3.504, 13.931, 24.358}},
		{"short intervals are grouped", sequenceOf(0, 1, 12), 0, 12, []float64{0, 4, 8}},
		{"clock starts late", []float64{0.4, 5.4, 10.4}, 0.4, 12, []float64{0, 5, 10}},
		{"exactly the limit", []float64{0, 12}, 0, 24, []float64{0, 12}},
		{"one interval too long", []float64{0, 5, 17.1}, 0, 20, nil},
		{"tail too long", []float64{0, 5}, 0, 18, nil},
		{"tail split at an earlier keyframe", []float64{0, 5, 8}, 0, 18, []float64{0, 5, 8}},
		{"no keyframe at the start", []float64{2, 6}, 0, 10, nil},
		{"out of order", []float64{0, 6, 5}, 0, 10, nil},
		{"keyframe past the end", []float64{0, 6, 11}, 0, 10, nil},
		{"start too late", []float64{1.5}, 1.5, 10, nil},
		{"not a number", []float64{0, math.NaN()}, 0, 10, nil},
		{"unknown length", []float64{0}, 0, 0, nil},
		{"no index", nil, 0, 10, nil},
	} {
		p, err := planCopy(tc.keys, tc.start, tc.length)
		if tc.want == nil {
			if !errors.Is(err, errUnsuitableKeyframes) {
				t.Errorf("%s: accepted %+v", tc.name, p)
			}
			continue
		}
		if err != nil || !slices.EqualFunc(p.starts, tc.want, func(a, b float64) bool { return math.Abs(a-b) < 1e-9 }) {
			t.Errorf("%s: %+v, %v", tc.name, p, err)
		}
	}
}

// Whatever the keyframes, an accepted plan covers the media in order, cuts only
// on them and never exceeds the longest segment.
func TestPlanCopyInvariants(t *testing.T) {
	seed := uint64(1)
	next := func() float64 {
		seed = seed*6364136223846793005 + 1442695040888963407
		return float64(seed>>33) / (1 << 31)
	}
	accepted := 0
	for range 3000 {
		keys, at := []float64{}, 0.0
		for range 40 {
			keys = append(keys, at)
			at += 0.04 + next()*12.2
		}
		p, err := planCopy(keys, 0, at)
		if err != nil {
			continue
		}
		accepted++
		total := 0.0
		for i, d := range p.durations() {
			if total += d; d <= 0 || d > copySegMax+1e-9 || !slices.Contains(keys, p.starts[i]) {
				t.Fatalf("bad segment %d (%.3f s) for %v", i, d, keys)
			}
		}
		if math.Abs(total-at) > 1e-6 {
			t.Fatalf("covers %.3f of %.3f", total, at)
		}
	}
	if accepted < 100 {
		t.Fatalf("only %d plans accepted", accepted)
	}
}

func TestSplitterRefusesAStreamThatDoesNotMatch(t *testing.T) {
	installFastCapsForTest(t)
	c := makeClip(t, "a.mkv", 0, "b-adapt=0")
	ts := func(args ...string) []byte {
		full := append([]string{"-v", "error", "-copyts", "-t", "30", "-i", c.path, "-map", "0:v:0", "-c", "copy"}, args...)
		return []byte(runTool(t, "ffmpeg", append(full, "-avoid_negative_ts", "disabled", "-muxdelay", "0", "-muxpreload", "0", "-mpegts_flags", "+pat_pmt_at_frames", "-f", "mpegts", "pipe:1")...))
	}
	good := ts("-bsf:v", "h264_mp4toannexb,dump_extra=freq=keyframe")
	bare := bytes.ReplaceAll(good, []byte{0, 0, 1, 0x67}, []byte{0, 0, 1, 0x6C}) // SPS renamed to another unit
	early := ts("-bsf:v", "h264_mp4toannexb,dump_extra=freq=keyframe", "-output_ts_offset", "-1")
	late := ts("-bsf:v", "h264_mp4toannexb,dump_extra=freq=keyframe", "-output_ts_offset", "20")
	keys := c.keys[:slices.IndexFunc(c.keys, func(v float64) bool { return v > 30 })]
	plan, err := planCopy(keys, 0, 30)
	if err != nil {
		t.Fatal(err)
	}
	moved := &copyPlan{starts: slices.Clone(plan.starts), end: plan.end}
	moved.starts[2] += 0.2
	for name, tc := range map[string]struct {
		in   []byte
		plan *copyPlan
		seg  int
		want error
	}{
		"matches":           {good, plan, 0, nil},
		"other keyframe":    {good, moved, 0, errCopyDiverged},
		"other first frame": {late, plan, 1, errCopyDiverged},
		"starts early":      {good, plan, 1, nil},
		"no SPS or PPS":     {bare, plan, 0, errCopyDiverged},
		"negative time":     {early, plan, 0, errCopyDiverged},
		"garbage":           {bytes.Repeat([]byte("nope"), 200), plan, 0, errCopyDiverged},
	} {
		s := &tsSplitter{dir: t.TempDir(), plan: tc.plan, seg: tc.seg, published: func(int) error { return nil }}
		err := s.run(bytes.NewReader(tc.in))
		if err == nil {
			err = s.finish()
		}
		s.discard()
		if !errors.Is(err, tc.want) {
			t.Errorf("%s: %v", name, err)
		}
	}
	cut := &tsSplitter{dir: t.TempDir(), plan: plan, published: func(int) error { return nil }}
	if err := cut.run(bytes.NewReader(good[:len(good)/2])); err != nil || cut.finish() == nil {
		t.Error("published the segment of an interrupted read")
	}
}

func mp4Full(version byte, count uint32, words ...uint32) []byte {
	b := binary.BigEndian.AppendUint32([]byte{version, 0, 0, 0}, count)
	for _, w := range words {
		b = binary.BigEndian.AppendUint32(b, w)
	}
	return b
}

func TestMP4EditOffset(t *testing.T) {
	const minusOne = 0xFFFFFFFF
	for _, tc := range []struct {
		name string
		elst []byte
		want float64
		ok   bool
	}{
		{"none", nil, 0, true},
		{"skips the reorder delay", mp4Full(0, 1, 5000, 200, 1<<16), -0.2, true},
		{"late start", mp4Full(0, 2, 400, minusOne, 1<<16, 5000, 0, 1<<16), 0.4, true},
		{"64-bit", mp4Full(1, 2, 0, 400, minusOne, minusOne, 1<<16, 0, 5000, 0, 100, 1<<16), 0.3, true},
		{"two real edits", mp4Full(0, 2, 10, 0, 1<<16, 10, 500, 1<<16), 0, false},
		{"only empty", mp4Full(0, 1, 400, minusOne, 1<<16), 0, false},
		{"count past the box", mp4Full(0, 9, 1, 2, 3), 0, false},
	} {
		got, ok := mp4EditOffset(tc.elst, 1000, 1000)
		if ok != tc.ok || (ok && math.Abs(got-tc.want) > 1e-9) {
			t.Errorf("%s: %.3f, %v", tc.name, got, ok)
		}
	}
	if _, ok := mp4EditOffset(mp4Full(0, 1, 400, minusOne, 1<<16), 1000, 0); ok {
		t.Error("movie clock missing")
	}
}

func TestBoundedCacheStartsOver(t *testing.T) {
	c := newBoundedCache[int](2)
	c.put("a", 1)
	c.put("b", 2)
	c.put("c", 3)
	if _, ok := c.get("a"); ok {
		t.Error("kept past the limit")
	}
	if v, ok := c.get("c"); !ok || v != 3 {
		t.Error("lost the newest")
	}
}
