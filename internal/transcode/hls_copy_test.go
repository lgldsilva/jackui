package transcode

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestCopyModeSelection(t *testing.T) {
	opts := HLSStartOpts{VideoCodec: "copy", SourceSize: 10 << 20, ForceVOD: true}
	if !opts.allowCopy(true, 14) {
		t.Error("small complete file should use real VOD playlist")
	}
	if opts.allowCopy(true, 3600) {
		t.Error("long VOD must keep seek restart")
	}
	opts.ForceVOD = false
	if opts.allowCopy(true, 14) || !opts.allowCopy(false, 14) {
		t.Error("partial torrent must only copy when using EVENT")
	}
	opts.Variant.Height = 720
	if opts.allowCopy(false, 14) {
		t.Error("ABR budgets require encoding")
	}
	for _, tc := range []struct {
		enc       string
		copyAudio bool
		mode      string
	}{{"copy", true, "remux"}, {"copy", false, "audio"}, {"h264_nvenc", false, "gpu"}, {"libx264", false, "cpu"}} {
		s := HLSSession{spec: &encodeSpec{encoder: tc.enc, copyAudio: tc.copyAudio}}
		if s.PlaybackMode() != tc.mode {
			t.Error(tc)
		}
		if tc.enc != "copy" {
			continue
		}
		args := strings.Join(s.spec.args(0), " ")
		if !strings.Contains(args, "-c:v copy") || strings.Contains(args, "-vf") || strings.Contains(args, "-force_key_frames") || strings.Contains(args, "-c:a copy") != tc.copyAudio || s.spec.usesHWDecode() {
			t.Error(args)
		}
	}
}

func TestRemuxRealGOP(t *testing.T) {
	installFastCapsForTest(t)
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	path := filepath.Join(t.TempDir(), "irregular.mkv")
	out, err := exec.CommandContext(ctx, "ffmpeg", "-v", "error", "-f", "lavfi", "-i", "color=size=160x120:rate=10:duration=12", "-f", "lavfi", "-i", "sine=duration=12", "-c:v", "libx264", "-g", "60", "-c:a", "aac", path).CombinedOutput()
	if err != nil {
		t.Fatalf("fixture: %v %s", err, out)
	}
	m, err := NewHLSManager(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer m.Stop()
	for _, mode := range []string{"remux", "audio"} {
		f, err := os.Open(path)
		if err != nil {
			t.Fatal(err)
		}
		info, err := f.Stat()
		if err != nil {
			t.Fatal(err)
		}
		s, err := m.GetOrStart(ctx, HLSStartOpts{Key: mode, Source: f, SourceSize: info.Size(), ForceVOD: true, KnownDurationSec: 12, VideoCodec: "copy", PreserveSourceAudio: mode == "remux"})
		if err != nil {
			t.Fatal(err)
		}
		if err = s.WaitForMaster(ctx, 15*time.Second); err != nil {
			t.Fatal(err)
		}
		b, err := os.ReadFile(filepath.Join(s.Dir, hlsPlaylistFile))
		if err != nil {
			t.Fatal(err)
		}
		if s.IsVOD() || s.PlaybackMode() != mode || !strings.Contains(string(b), "#EXTINF:6.") || !strings.Contains(string(b), "#EXT-X-ENDLIST") {
			t.Fatalf("wrong playlist for %s: %s", mode, b)
		}
		if _, err = s.WaitForSegment(ctx, "seg_00001.ts", time.Second); err != nil {
			t.Fatal(err)
		}
	}
}

func TestPreferCopyNeedsDedicatedPlayback(t *testing.T) {
	for _, tc := range []struct {
		opts                    HLSStartOpts
		video, audio, copyVideo bool
	}{
		{HLSStartOpts{}, true, true, false},
		{HLSStartOpts{Playback: "test"}, false, true, false},
		{HLSStartOpts{Playback: "test", AudioOnly: true}, true, true, false},
		{HLSStartOpts{Playback: "test", Variant: Variant{Height: 720}}, true, true, false},
		{HLSStartOpts{Playback: "test"}, true, true, true},
		{HLSStartOpts{Playback: "test"}, true, false, true},
	} {
		o := tc.opts
		o.PreferCopy(tc.video, tc.audio)
		if (o.VideoCodec == "copy") != tc.copyVideo || o.PreserveSourceAudio != (tc.copyVideo && tc.audio) {
			t.Error(tc)
		}
	}
}

func TestReportedPlaybackModes(t *testing.T) {
	for _, tc := range []struct {
		spec *encodeSpec
		want string
	}{
		{nil, ""},
		{&encodeSpec{audioOnly: true}, "audio"},
		{&encodeSpec{encoder: "copy", copyAudio: true}, "remux"},
		{&encodeSpec{encoder: "copy"}, "audio"},
		{&encodeSpec{encoder: "h264_nvenc"}, "gpu"},
		{&encodeSpec{encoder: "libx264"}, "cpu"},
	} {
		session := &HLSSession{spec: tc.spec}
		if got := session.PlaybackMode(); got != tc.want {
			t.Errorf("%+v: got %q, want %q", tc.spec, got, tc.want)
		}
	}
}
