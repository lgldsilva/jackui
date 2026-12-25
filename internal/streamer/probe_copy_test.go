package streamer

import "testing"

func TestHLSCopyTracks(t *testing.T) {
	p, err := parseProbeOutput([]byte(`{"streams":[
	{"codec_type":"video","codec_name":"h264","width":1280,"height":720,"pix_fmt":"yuv420p","level":31,"bit_rate":"1800000","avg_frame_rate":"30000/1001"},
	{"codec_type":"audio","codec_name":"aac","index":1,"channels":2},
	{"codec_type":"audio","codec_name":"dts","index":2,"channels":6,"disposition":{"default":1}}]}`))
	if err != nil {
		t.Fatal(err)
	}
	if p.VideoBitrate != 1800000 || p.VideoFrameRate < 29.96 || p.VideoFrameRate > 29.98 {
		t.Fatalf("invalid media info: %+v", p)
	}
	for _, tc := range []struct {
		track int
		v, a  bool
	}{{-1, true, true}, {1, true, true}, {2, true, false}, {3, false, false}} {
		v, a := p.HLSCopyTracks(tc.track)
		if v != tc.v || a != tc.a {
			t.Errorf("track %d copy=(%v,%v)", tc.track, v, a)
		}
	}
	p.VideoPixelFormat = "yuv420p10le"
	if v, _ := p.HLSCopyTracks(-1); v {
		t.Error("10 bit must encode")
	}
	if parseVideoRate("1/0") != 0 || parseVideoRate("NaN/1") != 0 {
		t.Error("invalid rate")
	}
}

func TestLocalCopyTakesHighLevelsOnlyOnSmallPictures(t *testing.T) {
	p, err := parseProbeOutput([]byte(`{"streams":[{"codec_type":"video","codec_name":"h264","width":640,"height":480,"pix_fmt":"yuv420p","level":51,"avg_frame_rate":"25/1","has_b_frames":2}],"format":{"start_time":"0.067"}}`))
	if err != nil || p.VideoBFrames != 2 || p.StartTimeSec != 0.067 {
		t.Fatalf("%+v, %v", p, err)
	}
	if v, _ := p.HLSCopyTracks(-1); v {
		t.Error("torrents keep the old limit")
	}
	for _, tc := range []struct {
		w, h, level int
		fps         float64
		want        bool
	}{{640, 480, 51, 25, true}, {1280, 720, 52, 60, true}, {1280, 720, 60, 25, false}, {1920, 1080, 51, 25, false}, {1920, 1080, 42, 25, true}, {640, 480, 51, 0, false}, {640, 480, 51, 100, false}} {
		p.VideoWidth, p.VideoHeight, p.VideoLevel, p.VideoFrameRate = tc.w, tc.h, tc.level, tc.fps
		if v, _ := p.LocalHLSCopyTracks(-1); v != tc.want {
			t.Errorf("%+v: %v", tc, v)
		}
	}
}
