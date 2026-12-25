package transcode

import (
	"path/filepath"
	"strconv"
)

// A copied GOP can span many 4s slots. Never synthesize segment lengths or
// seek by segment index in this mode. For EVENT publish FFmpeg's incremental
// list as usual. For VOD use the actual finite index only on small, complete
// clips where waiting for the entire manifest is bounded. Keep instant random
// seek on long and partially downloaded VOD via the forced-keyframe encoder.
func (o HLSStartOpts) allowCopy(vod bool, duration float64) bool {
	if o.VideoCodec != "copy" || o.AudioOnly || o.Variant.Height != 0 {
		return false
	}
	if !vod {
		return true
	}
	return o.ForceVOD && duration > 0 && duration <= 180 && o.SourceSize > 0 && o.SourceSize <= 64<<20
}

func (s *HLSSession) CopiesVideo() bool {
	return s.spec != nil && s.spec.encoder == "copy" && !s.spec.audioOnly
}

func (s *HLSSession) PlaybackMode() string {
	if s.spec == nil {
		return ""
	}
	if s.spec.audioOnly {
		return "audio"
	}
	if s.spec.encoder == "copy" {
		if s.spec.copyAudio {
			return "remux"
		}
		return "audio"
	}
	if isHWEncoder(s.spec.encoder) {
		return "gpu"
	}
	return "cpu"
}

func (e *encodeSpec) copyArgs(args []string) []string {
	if e.copyAudio {
		args = append(args, "-c:a", "copy")
	} else {
		args = append(args, "-c:a", "aac", "-b:a", "192k", "-ac", "2")
	}
	if e.long != nil {
		return append(args, e.long.outputArgs()...)
	}
	playlistType := "event"
	if e.copyVOD {
		playlistType = "vod"
	}
	return append(args, "-muxdelay", "0", "-muxpreload", "0", "-f", "hls", "-hls_time", strconv.Itoa(hlsSegDur),
		"-hls_list_size", "0", "-hls_flags", "temp_file",
		"-hls_playlist_type", playlistType, "-hls_segment_filename", filepath.Join(e.dir, "seg_%05d.ts"),
		"-y", filepath.Join(e.dir, hlsPlaylistFile))
}

// PreferCopy records a server-probed candidate. The final VOD decision depends
// on duration and source completeness, both resolved by buildSession.
func (o *HLSStartOpts) PreferCopy(video, audio bool) {
	if !video || o.Playback == "" || o.AudioOnly || o.Variant.Height != 0 {
		return
	}
	o.VideoCodec = "copy"
	o.PreserveSourceAudio = audio
}
