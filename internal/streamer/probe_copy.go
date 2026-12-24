package streamer

import (
	"strconv"
	"strings"
)

func (p *ProbeResult) setVideoFacts(streams []ffprobeStream) {
	for _, st := range streams {
		if st.CodecType != "video" {
			continue
		}
		p.VideoProfile, p.VideoPixelFormat = st.Profile, st.PixelFormat
		if st.Level > 0 {
			p.VideoLevel = st.Level
		}
		if n, err := strconv.ParseInt(st.Bitrate, 10, 64); err == nil && n > 0 {
			p.VideoBitrate = n
		}
		p.VideoFrameRate = parseVideoRate(st.FrameRate)
		p.VideoBFrames = st.BFrames
		return
	}
}

func parseVideoRate(value string) float64 {
	n, d, _ := strings.Cut(value, "/")
	numerator, errN := strconv.ParseUint(n, 10, 32)
	denominator, errD := strconv.ParseUint(d, 10, 32)
	if errN != nil || errD != nil || denominator == 0 {
		return 0
	}
	return float64(numerator) / float64(denominator)
}

// HLSCopyTracks limits pass-through to 8-bit H.264 compatible with our TS
// players. Match the exact audio map FFmpeg uses, not the disposition flag.
func (p ProbeResult) HLSCopyTracks(track int) (video, audio bool) {
	return p.hlsCopyTracks(track, 42)
}

// LocalHLSCopyTracks also takes the high levels that old encodes declare on small
// pictures (5.1 on 480p is common): what they really need is far below that.
func (p ProbeResult) LocalHLSCopyTracks(track int) (video, audio bool) {
	if p.VideoWidth <= 1280 && p.VideoHeight <= 720 && p.VideoFrameRate > 0 && p.VideoFrameRate <= 60 {
		return p.hlsCopyTracks(track, 52)
	}
	return p.hlsCopyTracks(track, 42)
}

func (p ProbeResult) hlsCopyTracks(track, maxLevel int) (video, audio bool) {
	if p.VideoCodec != "h264" || p.VideoPixelFormat != "yuv420p" || p.VideoLevel <= 0 || p.VideoLevel > maxLevel ||
		p.VideoHeight <= 0 || p.VideoHeight > 1080 || p.VideoWidth <= 0 || p.VideoWidth > 1920 {
		return false, false
	}
	for _, a := range p.Audio {
		if track <= 0 || a.Index == track {
			return true, a.Codec == "aac" && a.Channels > 0 && a.Channels <= 2
		}
	}
	if len(p.Audio) == 0 && track <= 0 {
		return true, true
	}
	return false, false
}
