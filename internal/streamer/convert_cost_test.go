package streamer

import "testing"

func TestConvertCost(t *testing.T) {
	probe := func(codec, pix string, w, h int, fps float64) *ProbeResult {
		return &ProbeResult{VideoCodec: codec, VideoPixelFormat: pix, VideoWidth: w, VideoHeight: h, VideoFrameRate: fps}
	}
	for name, c := range map[string]struct {
		probe *ProbeResult
		want  int
	}{
		"H.264 1080p":        {probe("h264", "yuv420p", 1920, 1080, 23.976), 1},
		"AVI":                {probe("mpeg4", "yuv420p", 640, 480, 29.97), 1},
		"HEVC up to 480":     {probe("hevc", "yuv420p10le", 854, 480, 24), 1},
		"HEVC 1080p":         {probe("hevc", "yuv420p10le", 1920, 1080, 24), 2},
		"HEVC 720p":          {probe("hevc", "yuv420p", 1280, 720, 24), 2},
		"AV1":                {probe("av1", "yuv420p", 1920, 1080, 24), 2},
		"H.264 10 bits":      {probe("h264", "yuv420p10le", 1920, 1080, 24), 2},
		"H.264 4K":           {probe("h264", "yuv420p", 3840, 2160, 24), 2},
		"H.264 60 fps":       {probe("h264", "yuv420p", 1920, 1080, 60), 2},
		"wide but few lines": {probe("hevc", "yuv420p", 3840, 480, 24), 2},
		"unknown rate":       {probe("h264", "yuv420p", 1920, 1080, 0), 2},
		"unknown size":       {probe("h264", "yuv420p", 0, 0, 24), 2},
		"not analysed":       {nil, 2},
	} {
		if got := ConvertCost(c.probe); got != c.want {
			t.Errorf("%s: %d, want %d", name, got, c.want)
		}
	}
}
